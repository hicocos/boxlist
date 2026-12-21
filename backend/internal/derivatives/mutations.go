package derivatives

import (
	"context"
	"path"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
)

var mutationEscaper = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")

// A successful in-app mutation is authoritative even if this directory has no
// auto rule. Revoke both sides of a rename in one transaction. Batch deletions
// are chunked to bound SQL parameters, expression depth and time under gate.
func (m *Manager) Mutated(ctx context.Context, storageID uint, paths ...string) error {
	var firstErr error
	for batch := range slices.Chunk(paths, 64) {
		parents := make(map[string]bool)
		conditions := make([]string, 0, len(batch))
		args := make([]any, 1, 1+2*len(batch))
		args[0] = storageID
		for _, p := range batch {
			if _, err := canonicalPath(p); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			parents[path.Dir(p)] = true
			conditions = append(conditions, "path = ? OR path LIKE ? ESCAPE '!'")
			args = append(args, p, mutationEscaper.Replace(p)+"/%")
		}
		if len(conditions) == 0 {
			continue
		}
		where := "storage_id = ? AND (" + strings.Join(conditions, " OR ") + ")"
		if err := m.revokePaths(ctx, where, args); err != nil && firstErr == nil {
			firstErr = err
		}
		for parent := range parents {
			m.Notify(parent)
		}
	}
	return firstErr
}

func (m *Manager) revokePaths(ctx context.Context, where string, args []any) error {
	m.gate.Lock()
	defer m.gate.Unlock()
	return m.transaction(ctx, func(tx *gorm.DB) error {
		if e := tx.Model(&Artifact{}).Where(where, args...).Where("state = ?", "ready").Updates(map[string]any{"state": "stale", "error": "source_changed"}).Error; e != nil {
			return e
		}
		return tx.Model(&DerivativeSource{}).Where(where, args...).Updates(map[string]any{"deleted": true, "observed_at": time.Now()}).Error
	})
}
