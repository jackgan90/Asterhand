package config

import (
	"time"

	"github.com/jackgan90/Asterhand/internal/operations"
)

func (m *Manager) SetJournal(j operations.Journal) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	m.journal = j
	return m.completePublication()
}
func (m *Manager) SaveOperation(c Config, i operations.Identity) error { return m.save(c, &i) }

// UpdateOperation atomically updates config with an automation operation publication under writeMu.
func (m *Manager) UpdateOperation(i operations.Identity, fn func(cur Config) (Config, error)) (Config, error) {
	return m.update(&i, fn)
}

func (m *Manager) completePublication() error {
	p := m.Get().Publication
	if p == nil {
		return nil
	}
	if m.journal == nil {
		return operations.ErrMissing
	}
	return operations.CompletePublication(m.journal, p.Identity, p.Result, time.Now())
}
