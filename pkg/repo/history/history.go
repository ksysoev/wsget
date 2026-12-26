package history

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"runtime"
	"strings"
)

const (
	// HistoryFileRigths is the mode of a history file that is created: only its owner can read and write it,
	// because saved requests often carry tokens and passwords.
	HistoryFileRigths = 0o600
	DefaultLimit      = 100

	// othersPermMask is the permission bits of the group and of other users.
	othersPermMask = 0o077

	// formatHeader is the first line of a history file whose requests are saved with backslashes escaped.
	// A file without it was saved by an older version, which escaped only newlines.
	formatHeader = "#wsget-history:v2"
)

var wordMatcher = regexp.MustCompile(`\b[\w-]{3,}\b`) // Match words with at least 3 characters

// requestEscaper encodes a request as one line: a backslash becomes `\\` and a newline becomes `\n`.
var requestEscaper = strings.NewReplacer(`\`, `\\`, "\n", `\n`)

// History maintains a record of command requests, enabling storage, retrieval, and navigation through past requests.
type History struct {
	index *Dictionary
	// restrictErr is the failure of LoadFromFile to restrict the file's permissions to its owner, if any.
	// Close reports it when it leaves the file alone; when it saves, the restriction is tried again.
	restrictErr error
	fileName    string
	requests    []string
	limit       int
	pos         int
	// loaded is the number of requests at the start of requests that came from the file or are already saved to it.
	// The requests after them were added by this session, and Close appends only those to the file.
	loaded int
}

// NewHistory creates and returns a new History instance with default settings and an initial empty requests slice.
func NewHistory(fileName string) *History {
	return &History{
		index:    NewDictionary(nil),
		fileName: fileName,
		limit:    DefaultLimit,
		requests: make([]string, 0, DefaultLimit),
		pos:      0,
	}
}

// LoadFromFile loads the command history from the specified file.
// It opens the file with the given filename and reads its contents.
// Each line in the file represents a request and is added to a History instance.
// A newline within a request is stored as "\n" and a backslash as "\\"; both are restored on load.
// A file saved by an older version, which did not escape backslashes, is read the way that version read it.
// A last line without a trailing newline is loaded like any other line.
// A missing file is created, readable and writable by its owner only.
// An existing file that the group or other users can access loses those permissions; if they cannot be
// removed the file is loaded all the same, and Close reports it when it saves.
// The loaded requests are remembered as already saved: Close adds only the requests added after the load.
// Returns a pointer to a History instance or an error if the file cannot be opened, read or closed.
func LoadFromFile(fileName string) (*History, error) {
	fileHandler, err := os.OpenFile(fileName, os.O_RDONLY|os.O_CREATE, HistoryFileRigths)
	if err != nil {
		return nil, fmt.Errorf("failed to open history file: %w", err)
	}

	h := NewHistory(fileName)

	// Best effort: a file that cannot be restricted is still loaded, and Close reports the failure.
	h.restrictErr = restrictToOwner(fileHandler)

	if err := h.readRequests(fileHandler); err != nil {
		_ = fileHandler.Close()

		return nil, fmt.Errorf("failed to read history file %q: %w", fileName, err)
	}

	if err := fileHandler.Close(); err != nil {
		return nil, fmt.Errorf("failed to close history file: %w", err)
	}

	h.loaded = len(h.requests)

	return h, nil
}

// readRequests reads requests from r, one per line, and adds them to the history.
// When the first non-blank line is the format header, the lines after it are decoded with unescapeRequest.
// Without the header the input is in the older format, where only newlines were escaped:
// every "\n" in a line is read as a newline and other backslashes are kept.
// The last line is added even when it has no trailing newline.
// It returns an error if reading fails before the end of the input is reached;
// the text read together with that error is not added, as it may be incomplete.
func (h *History) readRequests(r io.Reader) error {
	reader := bufio.NewReader(r)
	decode := unescapeLegacyRequest
	first := true // no non-blank line has been read yet

	for {
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}

		line = strings.TrimSpace(line)

		switch {
		case line == "":
		case first && line == formatHeader:
			decode = unescapeRequest
			first = false
		default:
			h.AddRequest(decode(line))

			first = false
		}

		if err != nil {
			return nil
		}
	}
}

// unescapeLegacyRequest decodes a line saved by a version that escaped only newlines.
// A backslash that was part of the request cannot be told from an escaped newline there,
// so every "\n" becomes a newline.
func unescapeLegacyRequest(line string) string {
	return strings.ReplaceAll(line, `\n`, "\n")
}

// unescapeRequest decodes a line written with requestEscaper: `\\` becomes a backslash and `\n` a newline.
// A backslash followed by any other character, or at the end of the line, is kept as it is,
// so a line edited by hand loses no text.
func unescapeRequest(line string) string {
	if !strings.Contains(line, `\`) {
		return line
	}

	var b strings.Builder

	b.Grow(len(line))

	for i := 0; i < len(line); i++ {
		if line[i] != '\\' || i+1 == len(line) {
			b.WriteByte(line[i])
			continue
		}

		switch line[i+1] {
		case '\\':
			b.WriteByte('\\')
		case 'n':
			b.WriteByte('\n')
		default:
			// Not an escape: keep the backslash and read the next character on its own.
			b.WriteByte('\\')

			continue
		}

		i++ // the escaped character is consumed together with its backslash
	}

	return b.String()
}

// Close saves the requests added since the history was loaded by merging them into the file, and closes the file.
// The file is read again, so requests saved by other sessions in the meantime are kept; the added requests
// go after them, a request equal to the one before it is dropped, and the newest requests up to the limit are
// written back in place. A history made with NewHistory was never loaded, so all its requests count as added.
// When no request was added the file is not opened at all: it is not created, truncated or changed in any way;
// a failure of LoadFromFile to restrict its permissions is still reported.
// The file is closed even when writing fails.
// A missing file counts as empty and is created, readable and writable by its owner only.
// An existing file that the group or other users can access loses those permissions before the requests are written;
// if they cannot be removed the requests are saved all the same.
// It returns an error if the operation fails. When the file cannot be read, nothing is written and the file
// stays as it is. A failure to restrict the permissions, a failure to write and a failure to close are all reported.
func (h *History) Close() error {
	added := h.requests[h.loaded:]
	if len(added) == 0 {
		if h.restrictErr != nil {
			return fmt.Errorf("failed to restrict permissions of history file %q: %w", h.fileName, h.restrictErr)
		}

		return nil
	}

	merged, err := h.mergeWithFile(added)
	if err != nil {
		return fmt.Errorf("failed to read history file %q before saving, new requests are not saved: %w", h.fileName, err)
	}

	fileHandler, err := os.OpenFile(h.fileName, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, HistoryFileRigths)
	if err != nil {
		return fmt.Errorf("failed to open history file %q for writing: %w", h.fileName, err)
	}

	if err := merged.save(fileHandler); err != nil {
		return err
	}

	h.loaded = len(h.requests)

	return nil
}

// mergeWithFile returns a history that holds the requests currently in the file followed by added.
// The file is read in either format; a missing file counts as empty.
// A request equal to the one before it is dropped, the same way AddRequest drops it.
// It returns an error if the file cannot be opened, read or closed.
func (h *History) mergeWithFile(added []string) (*History, error) {
	merged := NewHistory(h.fileName)
	merged.limit = h.limit

	fileHandler, err := os.Open(h.fileName)

	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		readErr := merged.readRequests(fileHandler)

		if err := errors.Join(readErr, fileHandler.Close()); err != nil {
			return nil, err
		}
	}

	for _, request := range added {
		merged.AddRequest(request)
	}

	return merged, nil
}

// modeFile is an open file whose mode can be read and changed.
type modeFile interface {
	Stat() (os.FileInfo, error)
	Chmod(mode os.FileMode) error
}

// save restricts the permissions of the open history file f to its owner, writes the recent requests to it and closes it.
// The requests are written even when the permissions cannot be restricted.
// It returns the restriction error and the error of saveRequests, joined when both occur.
func (h *History) save(f interface {
	modeFile
	io.WriteCloser
}) error {
	var err error

	if restrictErr := restrictToOwner(f); restrictErr != nil {
		err = fmt.Errorf("failed to restrict permissions of history file %q: %w", h.fileName, restrictErr)
	}

	return errors.Join(err, h.saveRequests(f))
}

// restrictToOwner removes the permissions of the group and of other users from the open file f.
// The owner's permissions are kept as they are, and a file that only its owner can access is not touched.
// Only a regular file is changed: a history file can be a symbolic link to a device such as /dev/null,
// whose mode must stay as it is. A link to a regular file is followed, so its target is restricted.
// It does nothing on Windows, where these permission bits do not control access.
// It returns an error if the file's mode cannot be read or changed.
func restrictToOwner(f modeFile) error {
	if runtime.GOOS == "windows" {
		return nil
	}

	info, err := f.Stat()
	if err != nil {
		return err
	}

	if !info.Mode().IsRegular() {
		return nil
	}

	perm := info.Mode().Perm()
	if perm&othersPermMask == 0 {
		return nil
	}

	return f.Chmod(perm &^ othersPermMask)
}

// saveRequests writes the recent requests to f, one per line, and closes f.
// f is closed on every path, also when writing or flushing fails.
// It returns the write or flush error and the close error, joined when both occur.
func (h *History) saveRequests(f io.WriteCloser) error {
	err := h.writeRequests(f)

	if closeErr := f.Close(); closeErr != nil {
		err = errors.Join(err, fmt.Errorf("failed to close history file %q: %w", h.fileName, closeErr))
	}

	return err
}

// writeRequests writes the format header and then the recent requests to w, one per line.
// Inside a request a backslash is escaped as "\\" and a newline as "\n", so the request is read back unchanged.
// It returns an error if writing or flushing fails.
func (h *History) writeRequests(w io.Writer) error {
	writer := bufio.NewWriter(w)

	if _, err := writer.WriteString(formatHeader + "\n"); err != nil {
		return fmt.Errorf("failed to write to history file %q: %w", h.fileName, err)
	}

	var pos int
	if len(h.requests) < h.limit {
		pos = 0
	} else {
		pos = len(h.requests) - h.limit
	}

	for _, request := range h.requests[pos:] {
		request = strings.TrimSpace(request)
		if request == "" {
			continue
		}

		_, err := writer.WriteString(requestEscaper.Replace(request) + "\n")
		if err != nil {
			return fmt.Errorf("failed to write to history file %q: %w", h.fileName, err)
		}
	}

	if err := writer.Flush(); err != nil {
		return fmt.Errorf("failed to flush history file %q: %w", h.fileName, err)
	}

	return nil
}

// AddRequest adds a new request to the history if it is not empty and not a duplicate of the last request.
func (h *History) AddRequest(request string) {
	if request == "" {
		return
	}

	if len(h.requests) > 0 {
		if h.requests[len(h.requests)-1] == request {
			return
		}
	}

	h.requests = append(h.requests, request)
	h.pos = len(h.requests)

	words := parseWordsFromRequest(request)

	h.index.AddWords(words)
}

// PrevRequest returns the previous request from the history. If at the beginning of the history, it returns an empty string.
func (h *History) PrevRequest() string {
	if h.pos <= 0 {
		return ""
	}

	h.pos--
	req := h.requests[h.pos]

	return req
}

// NextRequest returns the next request from the history. If at the end of the history, it returns an empty string.
func (h *History) NextRequest() string {
	if h.pos >= len(h.requests) {
		return ""
	}

	h.pos++

	if h.pos == len(h.requests) {
		return ""
	}

	req := h.requests[h.pos]

	return req
}

// ResetPosition resets the position in the history to the end, allowing traversal from the latest request again.
func (h *History) ResetPosition() {
	if len(h.requests) == 0 {
		return
	}

	h.pos = len(h.requests)
}

// AddWordsToIndex adds a list of words to the history's index for efficient search and retrieval.
// It takes words, a slice of strings, representing the words to be added.
// This method does not return any value and ensures the words are uniquely added and sorted in the index.
func (h *History) AddWordsToIndex(words []string) {
	h.index.AddWords(words)
}

// Search finds the longest common prefix of words in the history index that match the given prefix.
// It takes prefix of type string, representing the search prefix to be matched.
// It returns a string containing the longest common prefix among matching words.
func (h *History) Search(prefix string) string {
	return h.index.Search(prefix)
}

// parseWordsFromRequest extracts and returns all words from the given request string.
// It takes a request of type string.
// It returns a slice of strings containing all words with a minimum length of 3 characters from the request string.
func parseWordsFromRequest(request string) []string {
	return wordMatcher.FindAllString(request, -1)
}
