//go:build windows

package activation

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"time"

	"github.com/Microsoft/go-winio"
	"github.com/jackgan90/Asterhand/internal/platform/winfs"
	"golang.org/x/sys/windows"
)

const (
	activationTimeout = 15 * time.Second
	maxTargetBytes    = 512
)

func pipeName(home string) (string, error) {
	if home == "" {
		return "", ErrUnavailable
	}
	path, err := winfs.PathIdentity(home)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256([]byte(path))
	return `\\.\pipe\asterhand-activate-` + hex.EncodeToString(hash[:16]), nil
}

type listener struct {
	net.Listener
	cancel context.CancelFunc
}

// Listen claims the first local pipe instance. The protected DACL grants
// access only to this user. Medium integrity allows an ordinary launcher
// to activate a node started with an elevated token for the same account.
func Listen(home string, handle func(Target) error) (io.Closer, error) {
	if handle == nil {
		return nil, ErrUnavailable
	}
	name, err := pipeName(home)
	if err != nil {
		return nil, err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	pipe, err := winio.ListenPipe(name, &winio.PipeConfig{
		SecurityDescriptor: "D:P(A;;GA;;;" + user.User.Sid.String() + ")S:(ML;;NW;;;ME)",
		InputBufferSize:    maxTargetBytes, OutputBufferSize: maxTargetBytes,
	})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for {
			conn, err := pipe.Accept()
			if err != nil {
				return
			}
			go serve(ctx, conn, handle)
		}
	}()
	return &listener{pipe, cancel}, nil
}

func (l *listener) Close() error {
	l.cancel()
	return l.Listener.Close()
}

func serve(ctx context.Context, conn net.Conn, handle func(Target) error) {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if conn.SetDeadline(time.Now().Add(activationTimeout)) != nil {
		return
	}
	line, err := bufio.NewReaderSize(conn, maxTargetBytes).ReadSlice('\n')
	if err != nil {
		return
	}
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	var target *Target
	if d.Decode(&target) != nil || target == nil || d.Decode(new(any)) != io.EOF || !target.Valid() || ctx.Err() != nil {
		return
	}
	var result byte
	if handle(*target) == nil {
		result = 1
	}
	_, _ = conn.Write([]byte{result})
}

var allowForeground = windows.NewLazySystemDLL("user32.dll").NewProc("AllowSetForegroundWindow")

// Activate passes foreground permission to the node before asking it to
// activate its GUI process. Windows may still enforce the user's focus policy.
func Activate(home string, target Target) error {
	if !target.Valid() {
		return ErrInvalidTarget
	}
	name, err := pipeName(home)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), activationTimeout)
	defer cancel()
	conn, err := winio.DialPipeContext(ctx, name)
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	var pid uint32
	fd := conn.(interface{ Fd() uintptr }).Fd()
	if err := windows.GetNamedPipeServerProcessId(windows.Handle(fd), &pid); err != nil {
		return err
	}
	allowForeground.Call(uintptr(pid))
	if err := json.NewEncoder(conn).Encode(target); err != nil {
		return err
	}
	var ack [1]byte
	if _, err := io.ReadFull(conn, ack[:]); err != nil {
		return err
	}
	if ack[0] != 1 {
		return ErrUnavailable
	}
	return nil
}
