//go:build !windows

package keyboard

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// unknownTerm is a terminal that no system describes and whose name does not resemble a built-in one.
const unknownTerm = "wsget-unknown"

// buildEntry returns a compiled terminfo entry in the format of term(5), in which every key has the given sequence.
func buildEntry(sequence string) []byte {
	const (
		magic = 0o432
		// count covers the capabilities in tiKeys: the last one is F12, number 217.
		count = 218
	)

	table := sequence + "\x00"

	var entry []byte
	for _, value := range []uint16{magic, 0, 0, 0, count, uint16(len(table))} { //nolint:gosec // the table is small
		entry = binary.LittleEndian.AppendUint16(entry, value)
	}

	entry = append(entry, make([]byte, 2*count)...)

	return append(entry, table...)
}

func TestSetupTerm(t *testing.T) {
	const sequence = "\x1b[test~"

	valid := buildEntry(sequence)

	entryKeys := make([]string, len(tiKeys))
	for i := range entryKeys {
		entryKeys[i] = sequence
	}

	tests := []struct {
		name string
		term string
		// entry is the terminfo entry of term. It is missing if entry is nil.
		entry       []byte
		wantKeys    []string
		wantErr     bool
		wantMissing bool
	}{
		{name: "entry", term: unknownTerm, entry: valid, wantKeys: entryKeys},
		{name: "built-in keys", term: "xterm", wantKeys: xtermKeys},
		{name: "built-in keys of a similar name", term: "xterm-unknown", wantKeys: xtermKeys},
		{name: "missing", term: unknownTerm, wantErr: true, wantMissing: true},
		{name: "empty", term: unknownTerm, entry: []byte{}, wantErr: true},
		{name: "cut short", term: unknownTerm, entry: valid[:len(valid)/2], wantErr: true},
		{name: "unknown format", term: unknownTerm, entry: make([]byte, len(valid)), wantErr: true},
		{name: "TERM is not set", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()

			if tt.entry != nil {
				path := filepath.Join(dir, tt.term[:1], tt.term)
				require.NoError(t, os.Mkdir(filepath.Dir(path), 0o700))
				require.NoError(t, os.WriteFile(path, tt.entry, 0o600))
			}

			t.Setenv("TERM", tt.term)
			t.Setenv("TERMINFO", dir)

			err := setupTerm()
			if tt.wantErr {
				require.Error(t, err)
				assert.Equal(t, tt.wantMissing, errors.Is(err, ErrNoTerminfo), err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.wantKeys, keys[:len(tiKeys)])
		})
	}
}
