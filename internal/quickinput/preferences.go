package quickinput

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/platform/winfs"
)

type Preferences struct {
	Publication *operations.Publication `json:"automation_publication,omitempty"`
	Schema      int                     `json:"schema_version"`
	Revision    string                  `json:"revision"`
	Enabled     bool                    `json:"enabled"`
	Binding     Binding                 `json:"binding"`
	Theme       string                  `json:"theme_id"`
	Locale      string                  `json:"locale"`
}

func Defaults() Preferences {
	return Preferences{
		Schema:   1,
		Revision: model.ID(),
		Enabled:  true,
		Binding:  DefaultBinding(),
		Theme:    "star",
		Locale:   "auto",
	}
}

func (p Preferences) validated() (Preferences, error) {
	if p.Locale == "" {
		p.Locale = "auto"
	}
	if p.Schema != 1 || p.Revision == "" || len(p.Revision) > 100 {
		return p, i18n.Err("err.quickinput.prefs_invalid_schema")
	}
	if p.Theme != "star" && p.Theme != "frost" {
		return p, i18n.Err("err.quickinput.prefs_builtin_theme")
	}
	if !i18n.ValidPreference(p.Locale) {
		return p, i18n.Err("err.quickinput.prefs_invalid_locale")
	}
	binding, err := p.Binding.Normalize()
	p.Binding = binding
	return p, err
}

type PreferencesStore struct{ path string }

func NewPreferencesStore(home string) *PreferencesStore {
	return &PreferencesStore{filepath.Join(home, "desktop-settings.json")}
}

func (s *PreferencesStore) Load() (Preferences, error) {
	f, err := os.Open(s.path)
	if errors.Is(err, os.ErrNotExist) {
		p := Defaults()
		return p, s.Save(p)
	}
	if err != nil {
		return Preferences{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 16*1024+1))
	if err != nil {
		return Preferences{}, err
	}
	if len(b) > 16*1024 {
		return Preferences{}, i18n.Err("err.quickinput.prefs_oversized")
	}
	var p Preferences
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&p); err != nil {
		return p, i18n.Err("err.quickinput.prefs_corrupt")
	}
	if decoder.Decode(new(any)) != io.EOF {
		return p, i18n.Err("err.quickinput.prefs_extra")
	}
	return p.validated()
}

func (s *PreferencesStore) Save(p Preferences) error {
	p, err := p.validated()
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return writePreferenceFile(s.path, b)
}

func writePreferenceFile(path string, b []byte) error {
	return winfs.AtomicWriteFile(
		path,
		append(b, '\n'),
		0600,
		winfs.WithTempPattern(".desktop-settings-*"),
		winfs.WithReplaceMode(winfs.ReplaceWriteThrough),
	)
}

func (s *PreferencesStore) PreserveInvalid() error {
	f, err := os.Open(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	backup, err := os.OpenFile(s.path+".recovery-"+model.ID(), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(backup, f)
	if err == nil {
		err = backup.Sync()
	}
	closeErr := backup.Close()
	if err != nil {
		return err
	}
	return closeErr
}
