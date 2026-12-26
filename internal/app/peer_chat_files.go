package app

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/chatmedia"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

// Each request starts with a bounded JSON line. Only a range request has
// binary payload. An explicit probe distinguishes a new empty file from a
// query for its progress.
type peerFileHeader struct {
	Role         string `json:"role_id"`
	Conversation string `json:"conversation_id"`
	ID           string `json:"id"`
	Name         string `json:"name"`
	Digest       string `json:"sha256"`
	Size         int    `json:"size"`
	Offset       int    `json:"offset"`
	Probe        bool   `json:"probe,omitempty"`
	Cancel       bool   `json:"cancel,omitempty"`
}

type peerFileReply struct {
	Result wire.ImageResult    `json:"result"`
	Error  *conversation.Error `json:"error,omitempty"`
}

func validPeerFileDigest(digest string) bool {
	if len(digest) != 64 || digest != strings.ToLower(digest) {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

func validPeerFile(m wire.Image) bool {
	// Reject image-only fields, including unbounded texture labels that
	// would otherwise be copied to a small desktop IPC frame.
	return m == (wire.Image{Kind: "file", Format: "file", ID: m.ID, Name: m.Name, Size: m.Size, SHA256: m.SHA256}) &&
		wire.ValidFileID(m.ID) &&
		wire.ValidFileName(m.Name) && m.Size >= 0 && m.Size <= wire.MaxFileSize && validPeerFileDigest(m.SHA256)
}

func (h peerFileHeader) valid(length int64) bool {
	if !wire.ValidRoleID(h.Role) || !wire.ValidID(h.Conversation) || !wire.ValidFileID(h.ID) ||
		!wire.ValidFileName(h.Name) || !validPeerFileDigest(h.Digest) || h.Size < 0 || h.Size > wire.MaxFileSize ||
		h.Offset < 0 || h.Offset > h.Size {
		return false
	}
	if h.Probe || h.Cancel {
		return h.Probe != h.Cancel && h.Offset == 0 && length == 0
	}
	if h.Size == 0 {
		return length == 0
	}
	return length > 0 && length <= int64(min(wire.PeerFileChunk, h.Size-h.Offset))
}

func (a *App) receivePeerFile(w http.ResponseWriter, r *http.Request, p model.Peer) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	reject := func(err error) {
		send(w, http.StatusOK, peerFileReply{Error: conversation.PublicError(err)})
	}
	source := p.ID + "." + p.PairID
	if ok, _ := a.checkChatTurn(source, ""); !ok {
		reject(deniedChat())
		return
	}
	const headerLimit = 4096
	body := bufio.NewReaderSize(http.MaxBytesReader(w, r.Body, wire.PeerFileChunk+headerLimit), headerLimit)
	line, err := body.ReadSlice('\n')
	var h peerFileHeader
	if err != nil || json.Unmarshal(line, &h) != nil || !h.valid(r.ContentLength-int64(len(line))) {
		reject(conversation.FailKey("invalid_file", "err.chatfile.invalid"))
		return
	}
	if !a.ownsPeerConversation(source, h.Conversation) {
		reject(deniedChat())
		return
	}
	owner := incomingImageOwner(source, h.Conversation)
	if h.Cancel {
		// Cancellation can race with an in-flight write. Resolve the same
		// scoped ID without probing (a busy writer cannot answer a probe).
		id := chatmedia.PeerFileID(owner, h.Role, h.ID, h.Name, h.Digest)
		a.Chat.DiscardPeerUploads(owner, []string{id})
		send(w, http.StatusOK, peerFileReply{Result: wire.ImageResult{Done: true}})
		return
	}
	target := conversation.Target{Node: a.Chat.Target().Node, Role: h.Role}
	var src io.Reader
	if !h.Probe {
		src = body
		control := http.NewResponseController(w)
		deadline := time.Now().Add(wire.ImageUploadTimeout)
		_ = control.SetReadDeadline(deadline)
		_ = control.SetWriteDeadline(deadline)
	}
	v, err := a.Chat.ReceivePeerFile(r.Context(), owner, target, h.Conversation, h.ID, h.Name, h.Digest, h.Size, h.Offset, src)
	allowed, _ := a.checkChatTurn(source, "")
	if !allowed {
		if v.ID != "" {
			a.Chat.DiscardPeerUploads(owner, []string{v.ID})
		}
		err = deniedChat()
	}
	if err != nil {
		reject(err)
		return
	}
	send(w, http.StatusOK, peerFileReply{Result: v})
}

// Only a separate enqueue may dispatch a message, so a transport failure here
// is always safe to retry from an authoritative receiver offset.
func fileTransferFailed() error {
	return conversation.FailKey("file_transfer_failed", "err.chatfile.transfer")
}

func peerFileProbe(role, conv string, file chatmedia.File) peerFileHeader {
	m := file.Image
	return peerFileHeader{Role: role, Conversation: conv, ID: m.ID, Name: m.Name, Digest: file.Hash, Size: m.Size, Probe: true}
}

func (a *App) sendPeerFileRange(ctx context.Context, p model.Peer, h peerFileHeader, src io.Reader, size int) (wire.ImageResult, error) {
	var reply peerFileReply
	if src == nil {
		src = strings.NewReader("")
	}
	if err := a.Peers.SendChatFile(ctx, p, h, src, size, &reply); err != nil {
		return wire.ImageResult{}, fileTransferFailed()
	}
	current, err := a.Peers.Get(p.ID)
	if err != nil || current.Revoked || current.PairID != p.PairID || a.Config.Get().PeerListen == "" {
		return wire.ImageResult{}, deniedChat()
	}
	if reply.Error != nil {
		if reply.Error.Code == "unknown" || reply.Error.Code == "unavailable" || reply.Error.Code == "timeout" {
			return wire.ImageResult{}, fileTransferFailed()
		}
		return wire.ImageResult{}, reply.Error
	}
	v := reply.Result
	if h.Cancel && v.Done {
		return wire.ImageResult{Done: true}, nil
	}
	if h.Cancel || !wire.ValidFileID(v.ID) || v.Next < 0 || v.Next > h.Size ||
		(!h.Probe && v.Next != h.Offset+size) || (!v.Done && v.Next == h.Size && (!h.Probe || h.Size != 0)) {
		return wire.ImageResult{}, fileTransferFailed()
	}
	if v.Done && (v.Next != h.Size || v.Image == nil || !validPeerFile(*v.Image) || v.Image.ID != v.ID ||
		v.Image.Size != h.Size || v.Image.Name != h.Name || v.Image.SHA256 != h.Digest) {
		return wire.ImageResult{}, fileTransferFailed()
	}
	return v, nil
}

// confirmPeerFile deliberately never uploads. Enqueue only accepts complete
// originals, and the peer independently resolves them for this pairing.
func (a *App) confirmPeerFile(ctx context.Context, p model.Peer, role, conv string, file chatmedia.File) (conversation.Image, error) {
	v, err := a.sendPeerFileRange(ctx, p, peerFileProbe(role, conv, file), nil, 0)
	if err != nil {
		return conversation.Image{}, err
	}
	if !v.Done {
		return conversation.Image{}, fileTransferFailed()
	}
	return *v.Image, nil
}

func (a *App) syncPeerFile(ctx context.Context, p model.Peer, r conversation.Request) (conversation.Response, error) {
	out := conversation.Response{Target: r.Target}
	owner := outgoingImageOwner(p, r.Target.Role, r.ImageOwner)
	files, err := a.Chat.OutboundImages(owner, []string{r.Transfer.ID})
	if err != nil || len(files) != 1 || !validPeerFile(files[0].Image) {
		return out, conversation.FailKey("invalid_file", "err.chatfile.invalid")
	}
	file := files[0]
	h := peerFileProbe(r.Target.Role, r.Conversation, file)
	if r.Action == "file_cancel" {
		h.Cancel, h.Probe = true, false
	}
	// A previous range might have arrived even when its acknowledgement
	// didn't. Never seek from an unconfirmed caller offset.
	v, err := a.sendPeerFileRange(ctx, p, h, nil, 0)
	if err != nil {
		return out, err
	}
	if !v.Done {
		src, err := os.Open(file.Path)
		if err != nil {
			return out, conversation.FailKey("invalid_file", "err.chatfile.invalid")
		}
		defer src.Close()
		h.Probe, h.Offset = false, v.Next
		n := min(a.Peers.NextFileRange(p), h.Size-h.Offset)
		v, err = a.sendPeerFileRange(ctx, p, h, io.NewSectionReader(src, int64(h.Offset), int64(n)), n)
		if err != nil {
			return out, err
		}
	}
	// Remote IDs belong to remote history. Progress and cancellation always
	// refer to the sender's own draft and never replace its metadata.
	out.Media = &wire.ImageResult{ID: file.Image.ID, Next: v.Next, Done: v.Done}
	if v.Done && !h.Cancel {
		out.Media.Image = &file.Image
	}
	return out, nil
}
