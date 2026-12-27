package promptstore

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// backupTimeFormat is fixed-width with nanoseconds so names sort
// chronologically and two writes within one second never collide.
const backupTimeFormat = "20060102-150405.000000000"

// backupAndWrite backs up the current user.jsonl and then atomically replaces
// it with prompts. Callers validate the change first so that failed
// operations do not churn through the backup retention window.
func (s *JSONLStore) backupAndWrite(prompts []Prompt) error {
	if err := s.backupUserPrompts(); err != nil {
		return fmt.Errorf("backup failed: %w", err)
	}
	return s.writePromptsToFile(userFile, prompts)
}

// uniqueBackupPath returns a not-yet-existing backup path in dir of the form
// user.jsonl.<timestamp><suffix>.
func uniqueBackupPath(dir, suffix string) (string, error) {
	t := time.Now()
	for {
		path := filepath.Join(dir, userFile+"."+t.Format(backupTimeFormat)+suffix)
		if _, err := os.Lstat(path); err != nil {
			if os.IsNotExist(err) {
				return path, nil
			}
			return "", err
		}
		t = t.Add(time.Nanosecond)
	}
}

// validateBackupName rejects names that could escape the backups directory
// or that do not refer to a user.jsonl backup.
func validateBackupName(name string) error {
	if name == "" || name != filepath.Base(name) || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return fmt.Errorf("invalid backup name: %q", name)
	}
	if !strings.HasPrefix(name, userFile+".") {
		return fmt.Errorf("invalid backup name: %q does not start with %q", name, userFile+".")
	}
	return nil
}

// backupUserPrompts creates a timestamped backup of user.jsonl before any write operation.
// Automatically manages backup retention based on maxBackups setting.
func (s *JSONLStore) backupUserPrompts() error {
	userPath := filepath.Join(s.dataDir, userFile)

	// Check if user.jsonl exists
	if _, err := os.Stat(userPath); os.IsNotExist(err) {
		return nil // No file to backup
	}

	// Read current user.jsonl
	data, err := s.readFileFn(userPath)
	if err != nil {
		return fmt.Errorf("read user.jsonl: %w", err)
	}

	backupPath, err := uniqueBackupPath(filepath.Join(s.dataDir, "backups"), "")
	if err != nil {
		return fmt.Errorf("check backup path: %w", err)
	}

	// Write backup
	if err := s.writeFileFn(backupPath, data, 0o644); err != nil {
		return fmt.Errorf("write backup: %w", err)
	}

	// Clean old backups if maxBackups is set
	if s.maxBackups > 0 {
		if err := s.cleanOldBackups(); err != nil {
			// Log but don't fail - backup succeeded
			fmt.Fprintf(os.Stderr, "warning: failed to clean old backups: %v\n", err)
		}
	}

	return nil
}

// cleanOldBackups removes old backup files, keeping only the most recent maxBackups.
func (s *JSONLStore) cleanOldBackups() error {
	backupDir := filepath.Join(s.dataDir, "backups")

	// List all backups
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return fmt.Errorf("read backup dir: %w", err)
	}

	// Filter backup files
	var backups []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasPrefix(entry.Name(), "user.jsonl.") {
			backups = append(backups, entry.Name())
		}
	}

	// Sort backups (newest last due to timestamp format)
	sort.Strings(backups)

	// Remove old backups
	if len(backups) > s.maxBackups {
		toRemove := len(backups) - s.maxBackups
		for i := 0; i < toRemove; i++ {
			backupPath := filepath.Join(backupDir, backups[i])
			if err := os.Remove(backupPath); err != nil {
				return fmt.Errorf("remove backup %s: %w", backups[i], err)
			}
		}
	}

	return nil
}

// ListBackups returns a list of available backup files with timestamps.
func (s *JSONLStore) ListBackups() ([]string, error) {
	backupDir := filepath.Join(s.dataDir, "backups")

	entries, err := os.ReadDir(backupDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("read backup dir: %w", err)
	}

	var backups []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasPrefix(entry.Name(), "user.jsonl.") {
			backups = append(backups, entry.Name())
		}
	}

	// Sort newest first
	sort.Sort(sort.Reverse(sort.StringSlice(backups)))

	return backups, nil
}

// RestoreBackup restores user.jsonl from a backup file.
func (s *JSONLStore) RestoreBackup(backupName string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := validateBackupName(backupName); err != nil {
		return err
	}
	backupPath := filepath.Join(s.dataDir, "backups", backupName)
	userPath := filepath.Join(s.dataDir, userFile)

	// Read backup
	data, err := s.readFileFn(backupPath)
	if err != nil {
		return fmt.Errorf("read backup: %w", err)
	}

	// A failed safety backup must not block the restore.
	if currentData, err := s.readFileFn(userPath); err == nil {
		if safetyBackup, err := uniqueBackupPath(filepath.Join(s.dataDir, "backups"), ".pre-restore"); err == nil {
			_ = s.writeFileFn(safetyBackup, currentData, 0o644)
		}
	}

	// Restore from backup
	s.cache.invalidate()
	if err := s.writeFileFn(userPath, data, 0o644); err != nil {
		return fmt.Errorf("write restored user.jsonl: %w", err)
	}

	return nil
}
