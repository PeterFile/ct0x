package platform

import (
	"bytes"
	"crypto/sha256"
	"io"
	"os"
	"regexp"
	"runtime"
	"slices"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

const relayFileLimit = 1 << 20

var errRelayFile = domain.Problem{Code: domain.PreconditionFailed, Message: "接力文件或工作目录未通过核对，已停止交付"}
var relayFilePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*\.(md|txt|csv)$`)

type relayStamp struct {
	size              int64
	modified, changed unix.Timespec
}

type relaySlot struct {
	name    string
	file    *os.File
	mode    os.FileMode
	initial relayStamp
}

type relayWorkspace struct {
	mu            sync.Mutex
	root          *os.Root
	path          string
	dir           os.FileInfo
	created       relayStamp
	input, output relaySlot
	digest        [sha256.Size]byte
	ready         bool
}

func relayFileName(name string) bool {
	return len(name) <= 255 && relayFilePattern.MatchString(name)
}

func relayText(data []byte) bool {
	return len(data) <= relayFileLimit && len(bytes.TrimSpace(data)) > 0 && utf8.Valid(data) &&
		bytes.IndexFunc(data, func(r rune) bool {
			return unicode.IsControl(r) && r != '\r' && r != '\n' && r != '\t'
		}) < 0
}

func relayStat(file *os.File, named os.FileInfo, mode os.FileMode) (relayStamp, error) {
	held, err := file.Stat()
	if err != nil || held.Mode() != mode || named.Mode() != mode || !os.SameFile(held, named) {
		return relayStamp{}, errRelayFile
	}
	var st unix.Stat_t
	err = unix.Fstat(int(file.Fd()), &st)
	runtime.KeepAlive(file)
	if err != nil || st.Uid != uint32(os.Geteuid()) || uint32(st.Mode)&07777 != uint32(mode.Perm()) || mode.IsRegular() && st.Nlink != 1 {
		return relayStamp{}, errRelayFile
	}
	return relayStamp{st.Size, st.Mtim, st.Ctim}, nil
}

func (s relaySlot) stat(root *os.Root) (relayStamp, error) {
	named, err := root.Lstat(s.name)
	if err != nil {
		return relayStamp{}, errRelayFile
	}
	return relayStat(s.file, named, s.mode)
}

func (s *relaySlot) reserve(root *os.Root, data []byte) error {
	file, err := root.OpenFile(s.name, os.O_CREATE|os.O_EXCL|os.O_RDWR|unix.O_NOFOLLOW, s.mode)
	if err != nil {
		return errRelayFile
	}
	s.file = file
	if len(data) > 0 {
		if n, err := file.Write(data); err != nil || n != len(data) {
			return errRelayFile
		}
	}
	s.initial, err = s.stat(root)
	if err != nil || s.initial.size != int64(len(data)) {
		return errRelayFile
	}
	return nil
}

func (s relaySlot) read(state relayStamp) ([]byte, error) {
	if state.size <= 0 || state.size > relayFileLimit {
		return nil, errRelayFile
	}
	data := make([]byte, state.size)
	if n, err := s.file.ReadAt(data, 0); err != nil || n != len(data) {
		return nil, errRelayFile
	}
	return data, nil
}

func (w *relayWorkspace) directory(empty bool) (relayStamp, error) {
	real, _, current, err := workspacefs.ResolveRoot(w.path)
	if err != nil || real != w.path || !os.SameFile(w.dir, current) {
		return relayStamp{}, errRelayFile
	}
	dir, err := w.root.Open(".")
	if err != nil {
		return relayStamp{}, errRelayFile
	}
	defer dir.Close()
	before, err := relayStat(dir, current, os.ModeDir|0700)
	if err != nil {
		return relayStamp{}, errRelayFile
	}
	var want []string
	if !empty {
		want = append(want, w.output.name)
		if w.input.name != "" {
			want = append(want, w.input.name)
		}
	}
	names, err := dir.Readdirnames(len(want) + 1)
	slices.Sort(names)
	slices.Sort(want)
	if err != nil && err != io.EOF || !slices.Equal(names, want) {
		return relayStamp{}, errRelayFile
	}
	after, err := relayStat(dir, current, os.ModeDir|0700)
	if err != nil || before != after {
		return relayStamp{}, errRelayFile
	}
	return after, nil
}

func newRelayWorkspace(dir, workKey, input, output string, data []byte) (*relayWorkspace, error) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" || !relayFileName(output) || input == output ||
		input == "" && len(data) != 0 || input != "" && (!relayFileName(input) || !relayText(data)) {
		return nil, errRelayFile
	}
	real, key, info, err := workspacefs.ResolveRoot(dir)
	if err != nil || real != dir || key == "" || key != workKey {
		return nil, errRelayFile
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errRelayFile
	}
	w := &relayWorkspace{
		path: dir, dir: info, root: root,
		input:  relaySlot{name: input, mode: 0400},
		output: relaySlot{name: output, mode: 0600},
		digest: sha256.Sum256(data),
	}
	if _, err = w.directory(true); err == nil && input != "" {
		err = w.input.reserve(root, data)
	}
	if err == nil {
		err = w.output.reserve(root, nil)
	}
	if err == nil {
		w.created, err = w.directory(false)
	}
	if err != nil {
		w.Close()
		return nil, err
	}
	return w, nil
}

func (w *relayWorkspace) verify() (relayStamp, error) {
	dir, err := w.directory(false)
	if err != nil || dir != w.created {
		return relayStamp{}, errRelayFile
	}
	if w.input.file != nil {
		state, err := w.input.stat(w.root)
		if err != nil || state != w.input.initial {
			return relayStamp{}, errRelayFile
		}
		data, err := w.input.read(state)
		if err != nil || sha256.Sum256(data) != w.digest {
			return relayStamp{}, errRelayFile
		}
		if after, err := w.input.stat(w.root); err != nil || after != state {
			return relayStamp{}, errRelayFile
		}
	}
	out, err := w.output.stat(w.root)
	if err != nil {
		return relayStamp{}, errRelayFile
	}
	if dir, err := w.directory(false); err != nil || dir != w.created {
		return relayStamp{}, errRelayFile
	}
	return out, nil
}

func (w *relayWorkspace) Check() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.root == nil {
		return errRelayFile
	}
	if state, err := w.verify(); err != nil || state != w.output.initial {
		w.close()
		return errRelayFile
	}
	w.ready = true
	return nil
}

func (w *relayWorkspace) Collect() ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	defer w.close()
	if w.root == nil || !w.ready {
		return nil, errRelayFile
	}
	before, err := w.verify()
	if err != nil {
		return nil, errRelayFile
	}
	data, err := w.output.read(before)
	if err != nil || !relayText(data) {
		return nil, errRelayFile
	}
	if after, err := w.verify(); err != nil || before != after {
		return nil, errRelayFile
	}
	return data, nil
}

func (w *relayWorkspace) close() {
	if w.root != nil {
		if w.input.file != nil {
			w.input.file.Close()
		}
		if w.output.file != nil {
			w.output.file.Close()
		}
		w.root.Close()
		w.root = nil
	}
}

func (w *relayWorkspace) Close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.close()
}
