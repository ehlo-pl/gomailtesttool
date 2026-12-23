// Package export provides shared helpers for exporting messages to disk.
package export

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// CreateExportDir creates and returns the export directory:
// <baseDir>/export/<YYYY-MM-DD>/. If baseDir is empty, the OS temp directory
// is used, reproducing the default %TEMP%/export/<date>/ layout.
func CreateExportDir(baseDir string) (string, error) {
	if baseDir == "" {
		baseDir = os.TempDir()
	}
	dateStr := time.Now().Format("2006-01-02")
	dir := filepath.Join(baseDir, "export", dateStr)

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("failed to create export directory %s: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("failed to secure export directory %s: %w", dir, err)
	}
	return dir, nil
}

// WriteFile writes data to path with owner-only permissions.
func WriteFile(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}

	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Truncate(0); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Seek(0, 0); err != nil {
		_ = file.Close()
		return err
	}
	if n, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	} else if n != len(data) {
		_ = file.Close()
		return io.ErrShortWrite
	}
	return file.Close()
}

// WriteUnique writes data to path with owner-only permissions and returns the
// path used. It never overwrites another message: if path exists with other
// content, "_2", "_3" and so on is added to the name. An existing file with the
// same content is reused.
func WriteUnique(path string, data []byte) (string, error) {
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext)
	for n := 2; ; n++ {
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			_, err = file.Write(data)
			if err = errors.Join(err, file.Close()); err != nil {
				_ = os.Remove(path) // incomplete
				return "", err
			}
			return path, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
		if existing, readErr := os.ReadFile(path); readErr == nil && bytes.Equal(existing, data) {
			return path, nil
		}
		path = fmt.Sprintf("%s_%d%s", base, n, ext)
	}
}

// Incomplete returns the error of an action that failed for some of total
// messages, or nil if errs is empty. verb is "exported" or "deleted".
func Incomplete(verb string, total int, errs []error) error {
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("%d of %d messages could not be %s: %w", len(errs), total, verb, errs[0])
}

// SanitizeFilename replaces filesystem-unsafe characters with underscores.
func SanitizeFilename(name string) string {
	invalid := []string{"<", ">", ":", "\"", "/", "\\", "|", "?", "*", "="}
	for _, char := range invalid {
		name = strings.ReplaceAll(name, char, "_")
	}
	return name
}
