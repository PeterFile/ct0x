package workspacefs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"agentworkspace/internal/domain"
)

var (
	ErrWorktreeVolumeBusy    = errors.New("工作树卷仍在使用，已保留写入保护")
	ErrWorktreeVolumeUnknown = errors.New("无法确认工作树卷状态，需保留写入保护")
	ErrWorktreeVolumeChanged = errors.New("工作树卷身份不匹配")
)

type WorktreeVolumePhase string

const (
	WorktreeVolumeCreating WorktreeVolumePhase = "creating"
	WorktreeVolumeDetached WorktreeVolumePhase = "detached"
	WorktreeVolumeWritable WorktreeVolumePhase = "writable"
	WorktreeVolumeSealing  WorktreeVolumePhase = "sealing"
	WorktreeVolumeSealed   WorktreeVolumePhase = "sealed"
	WorktreeVolumeReview   WorktreeVolumePhase = "review"
)

type WorktreeVolumeMount string

const (
	WorktreeVolumeNotMounted WorktreeVolumeMount = "unmounted"
	WorktreeVolumeWriteMount WorktreeVolumeMount = "read_write"
	WorktreeVolumeReadMount  WorktreeVolumeMount = "read_only"
)

type WorktreeVolumeFence string

const (
	WorktreeVolumeOrdinaryDetach   WorktreeVolumeFence = "ordinary_detach"
	WorktreeVolumeObservedDetached WorktreeVolumeFence = "observed_detached"
)

type WorktreeVolume struct {
	AttemptID    domain.ID           `json:"attempt_id"`
	Generation   string              `json:"generation"`
	VolumeUUID   string              `json:"volume_uuid,omitempty"`
	ImagePath    string              `json:"image_path"`
	WritablePath string              `json:"writable_path"`
	ReviewPath   string              `json:"review_path"`
	Phase        WorktreeVolumePhase `json:"phase"`
	Mount        WorktreeVolumeMount `json:"mount,omitempty"`
	Fence        WorktreeVolumeFence `json:"fence,omitempty"`
}

type volumeBackingIdentity struct {
	Inode uint64 `json:"inode"`
	Birth int64  `json:"birth_sec"`
	Nanos int64  `json:"birth_nsec"`
}

type volumeJournal struct {
	Version    int                    `json:"version"`
	Directory  string                 `json:"directory"`
	AttemptID  domain.ID              `json:"attempt_id"`
	Generation string                 `json:"generation"`
	Capacity   int64                  `json:"capacity_bytes"`
	UUID       string                 `json:"volume_uuid,omitempty"`
	Phase      WorktreeVolumePhase    `json:"phase"`
	Backing    volumeBackingIdentity  `json:"backing"`
	Fence      WorktreeVolumeFence    `json:"fence,omitempty"`
	Checkout   *volumeCheckoutJournal `json:"checkout,omitempty"`
}

type worktreeVolumeDriver interface {
	create(context.Context, string, string, int64) error
	observe(context.Context, WorktreeVolume) (WorktreeVolumeMount, string, error)
	attach(context.Context, string, string, bool) error
	detach(context.Context, string) error
}

type volumeControl struct {
	dir    string
	lock   *os.File
	state  volumeJournal
	driver worktreeVolumeDriver
}

func CreateWorktreeVolume(ctx context.Context, privateParent string, attemptID domain.ID, capacityBytes int64) (WorktreeVolume, error) {
	return createWorktreeVolume(ctx, privateParent, attemptID, capacityBytes, darwinWorktreeVolumeDriver{run: runWorktreeVolumeTool})
}

func InspectWorktreeVolume(ctx context.Context, privateParent string, attemptID domain.ID) (WorktreeVolume, error) {
	control, err := openVolumeControl(privateParent, attemptID, false, darwinWorktreeVolumeDriver{run: runWorktreeVolumeTool})
	if err != nil {
		return WorktreeVolume{}, err
	}
	defer control.lock.Close()
	observed, _, err := control.observe(ctx)
	if err == nil && !volumePhaseMatches(observed.Phase, observed.Mount) {
		err = ErrWorktreeVolumeUnknown
	}
	return observed, err
}

func SealWorktreeVolume(ctx context.Context, privateParent string, attemptID domain.ID, generation string) (WorktreeVolume, error) {
	return sealWorktreeVolume(ctx, privateParent, attemptID, generation, darwinWorktreeVolumeDriver{run: runWorktreeVolumeTool})
}

func RecoverWorktreeVolume(ctx context.Context, privateParent string, attemptID domain.ID, generation string) (WorktreeVolume, error) {
	return recoverWorktreeVolume(ctx, privateParent, attemptID, generation, darwinWorktreeVolumeDriver{run: runWorktreeVolumeTool})
}

func recoverWorktreeVolume(ctx context.Context, parent string, attemptID domain.ID, generation string, driver worktreeVolumeDriver) (WorktreeVolume, error) {
	control, err := openVolumeControl(parent, attemptID, false, driver)
	if err != nil {
		return WorktreeVolume{}, err
	}
	defer control.lock.Close()
	volume := control.receipt()
	if control.state.Generation != generation {
		return volume, ErrWorktreeVolumeChanged
	}
	switch control.state.Phase {
	case WorktreeVolumeCreating:
		if _, err := os.Lstat(volume.ImagePath); errors.Is(err, os.ErrNotExist) {
			return volume, nil
		} else if err != nil {
			return volume, errors.Join(ErrWorktreeVolumeUnknown, err)
		}
		mount, _, err := driver.observe(ctx, volume)
		if err != nil || mount != WorktreeVolumeNotMounted {
			return volume, errors.Join(ErrWorktreeVolumeUnknown, err)
		}
		next, err := newVolumeGeneration()
		if err != nil {
			return volume, err
		}
		control.state.Generation = next
		if err := control.save(); err != nil {
			return volume, err
		}
		return control.receipt(), nil
	case WorktreeVolumeSealing:
		observed, _, err := control.observe(ctx)
		if err != nil || observed.Mount != WorktreeVolumeNotMounted {
			return observed, errors.Join(ErrWorktreeVolumeUnknown, err)
		}
		control.state.Fence = WorktreeVolumeObservedDetached
		err = control.setPhase(WorktreeVolumeSealed)
		observed.Phase = control.state.Phase
		if err == nil {
			observed.Fence = control.state.Fence
		}
		return observed, err
	default:
		return volume, ErrWorktreeVolumeChanged
	}
}

func newVolumeGeneration() (string, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes[:]), nil
}

func UnmountWorktreeVolumeReview(ctx context.Context, privateParent string, attemptID domain.ID, generation string) (WorktreeVolume, error) {
	control, err := openVolumeControl(privateParent, attemptID, false, darwinWorktreeVolumeDriver{run: runWorktreeVolumeTool})
	if err != nil {
		return WorktreeVolume{}, err
	}
	defer control.lock.Close()
	if control.state.Generation != generation || !volumeIsFenced(control.state.Phase) {
		return control.receipt(), ErrWorktreeVolumeChanged
	}
	observed, _, err := control.observe(ctx)
	if err != nil {
		return observed, err
	}
	switch observed.Mount {
	case WorktreeVolumeNotMounted:
	case WorktreeVolumeReadMount:
		if err := control.driver.detach(ctx, observed.ReviewPath); err != nil {
			return control.afterDetachError(ctx, WorktreeVolumeReadMount, err)
		}
		observed, _, err = control.observe(ctx)
		if err != nil || observed.Mount != WorktreeVolumeNotMounted {
			return observed, errors.Join(ErrWorktreeVolumeUnknown, err)
		}
	default:
		return observed, ErrWorktreeVolumeChanged
	}
	err = control.setPhase(WorktreeVolumeSealed)
	observed.Phase = control.state.Phase
	return observed, err
}

func createWorktreeVolume(ctx context.Context, parent string, attemptID domain.ID, size int64, driver worktreeVolumeDriver) (WorktreeVolume, error) {
	if size <= 0 {
		return WorktreeVolume{}, ErrPath
	}
	control, err := openVolumeControl(parent, attemptID, true, driver)
	if err != nil {
		return WorktreeVolume{}, err
	}
	defer control.lock.Close()
	if control.state.Generation == "" {
		generation, err := newVolumeGeneration()
		if err != nil {
			return WorktreeVolume{}, err
		}
		control.state = volumeJournal{Version: 1, Directory: control.dir, AttemptID: attemptID,
			Generation: generation, Capacity: size, Phase: WorktreeVolumeCreating}
		if err := control.save(); err != nil {
			return control.receipt(), err
		}
	}
	volume := control.receipt()
	if control.state.Capacity != size {
		return volume, ErrWorktreeVolumeChanged
	}
	if control.state.Phase == WorktreeVolumeCreating {
		if _, err := os.Lstat(volume.ImagePath); !errors.Is(err, os.ErrNotExist) {
			return volume, errors.Join(ErrWorktreeVolumeUnknown, err)
		}
		if err := control.driver.create(ctx, volume.ImagePath, volumeLabel(volume), size); err != nil {
			return volume, errors.Join(ErrWorktreeVolumeUnknown, err)
		}
		identity, err := pinVolumeBacking(volume.ImagePath)
		if err != nil {
			return volume, errors.Join(ErrWorktreeVolumeUnknown, err)
		}
		control.state.Backing = identity
		if err := control.setPhase(WorktreeVolumeDetached); err != nil {
			return volume, err
		}
	}
	observed, uuid, err := control.observe(ctx)
	if err != nil {
		return observed, err
	}
	switch observed.Phase {
	case WorktreeVolumeWritable:
		if observed.Mount != WorktreeVolumeWriteMount {
			return observed, ErrWorktreeVolumeUnknown
		}
		return observed, nil
	case WorktreeVolumeDetached:
	default:
		return observed, ErrWorktreeVolumeChanged
	}
	if observed.Mount == WorktreeVolumeNotMounted {
		if err := prepareVolumeSlot(observed.WritablePath); err != nil {
			return observed, err
		}
		if err := control.driver.attach(ctx, observed.ImagePath, observed.WritablePath, false); err != nil {
			return observed, errors.Join(ErrWorktreeVolumeUnknown, err)
		}
		observed, uuid, err = control.observe(ctx)
	}
	if err != nil || observed.Mount != WorktreeVolumeWriteMount {
		return observed, errors.Join(ErrWorktreeVolumeUnknown, err)
	}
	control.state.UUID = uuid
	err = control.setPhase(WorktreeVolumeWritable)
	observed.Phase = control.state.Phase
	observed.VolumeUUID = control.state.UUID
	return observed, err
}

func sealWorktreeVolume(ctx context.Context, parent string, attemptID domain.ID, generation string, driver worktreeVolumeDriver) (WorktreeVolume, error) {
	control, err := openVolumeControl(parent, attemptID, false, driver)
	if err != nil {
		return WorktreeVolume{}, err
	}
	defer control.lock.Close()
	if control.state.Generation != generation || control.state.UUID == "" {
		return control.receipt(), ErrWorktreeVolumeChanged
	}
	volume, _, err := control.observe(ctx)
	if err != nil {
		return volume, err
	}
	switch volume.Phase {
	case WorktreeVolumeWritable, WorktreeVolumeSealing:
		if volume.Mount != WorktreeVolumeWriteMount {
			return volume, ErrWorktreeVolumeUnknown
		}
		if volume.Phase == WorktreeVolumeWritable {
			if err := control.setPhase(WorktreeVolumeSealing); err != nil {
				return volume, err
			}
			volume.Phase = WorktreeVolumeSealing
		}
		if err := control.driver.detach(ctx, volume.WritablePath); err != nil {
			return control.afterDetachError(ctx, WorktreeVolumeWriteMount, err)
		}
		volume, _, err = control.observe(ctx)
		if err != nil || volume.Mount != WorktreeVolumeNotMounted {
			return volume, errors.Join(ErrWorktreeVolumeUnknown, err)
		}
		control.state.Fence = WorktreeVolumeOrdinaryDetach
		if err := control.setPhase(WorktreeVolumeSealed); err != nil {
			return volume, err
		}
		volume.Phase, volume.Fence = WorktreeVolumeSealed, control.state.Fence
	case WorktreeVolumeSealed, WorktreeVolumeReview:
	default:
		return volume, ErrWorktreeVolumeChanged
	}
	if volume.Mount == WorktreeVolumeNotMounted {
		if err := prepareVolumeSlot(volume.ReviewPath); err != nil {
			return volume, err
		}
		if err := control.driver.attach(ctx, volume.ImagePath, volume.ReviewPath, true); err != nil {
			return volume, errors.Join(ErrWorktreeVolumeUnknown, err)
		}
		volume, _, err = control.observe(ctx)
	}
	if err != nil || volume.Mount != WorktreeVolumeReadMount {
		return volume, errors.Join(ErrWorktreeVolumeUnknown, err)
	}
	err = control.setPhase(WorktreeVolumeReview)
	volume.Phase = control.state.Phase
	return volume, err
}

func volumeIsFenced(phase WorktreeVolumePhase) bool {
	return phase == WorktreeVolumeSealed || phase == WorktreeVolumeReview
}

func volumePhaseMatches(phase WorktreeVolumePhase, mount WorktreeVolumeMount) bool {
	switch phase {
	case WorktreeVolumeDetached:
		return mount == WorktreeVolumeNotMounted
	case WorktreeVolumeWritable, WorktreeVolumeSealing:
		return mount == WorktreeVolumeWriteMount
	case WorktreeVolumeSealed, WorktreeVolumeReview:
		return mount == WorktreeVolumeNotMounted || mount == WorktreeVolumeReadMount
	default:
		return false
	}
}

func (control *volumeControl) observe(ctx context.Context) (WorktreeVolume, string, error) {
	volume := control.receipt()
	backing, err := readVolumeBacking(volume.ImagePath)
	if err != nil || backing != control.state.Backing {
		return volume, "", errors.Join(ErrWorktreeVolumeChanged, ErrWorktreeVolumeUnknown, err)
	}
	mount, uuid, err := control.driver.observe(ctx, volume)
	if err != nil {
		return volume, "", errors.Join(ErrWorktreeVolumeUnknown, err)
	}
	if mount != WorktreeVolumeNotMounted && control.state.UUID != "" && uuid != control.state.UUID {
		return volume, "", errors.Join(ErrWorktreeVolumeChanged, ErrWorktreeVolumeUnknown)
	}
	if volumeIsFenced(volume.Phase) && mount == WorktreeVolumeWriteMount {
		return volume, "", errors.Join(ErrWorktreeVolumeChanged, ErrWorktreeVolumeUnknown)
	}
	volume.Mount = mount
	return volume, uuid, nil
}

func (control *volumeControl) afterDetachError(ctx context.Context, mount WorktreeVolumeMount, operation error) (WorktreeVolume, error) {
	observed, _, verifyErr := control.observe(ctx)
	if verifyErr == nil && observed.Mount == mount && errors.Is(operation, ErrWorktreeVolumeBusy) {
		return observed, operation
	}
	return observed, errors.Join(ErrWorktreeVolumeUnknown, operation, verifyErr)
}

func (control *volumeControl) receipt() WorktreeVolume {
	state := control.state
	return WorktreeVolume{
		AttemptID: state.AttemptID, Generation: state.Generation, VolumeUUID: state.UUID, Phase: state.Phase, Fence: state.Fence,
		ImagePath:    filepath.Join(control.dir, "image-"+state.Generation+".sparseimage"),
		WritablePath: filepath.Join(control.dir, "write-"+state.Generation),
		ReviewPath:   filepath.Join(control.dir, "review-"+state.Generation),
	}
}

func volumeLabel(volume WorktreeVolume) string {
	return "AW-" + volume.Generation
}

func prepareVolumeSlot(path string) error {
	if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil || !privateStageDir(info) {
		return errors.Join(ErrWorktreeVolumeChanged, err)
	}
	items, err := os.ReadDir(path)
	if err != nil || len(items) != 0 {
		return errors.Join(ErrWorktreeVolumeChanged, err)
	}
	return nil
}

func openVolumeControl(parent string, attemptID domain.ID, allocate bool, driver worktreeVolumeDriver) (*volumeControl, error) {
	if !worktreeID.MatchString(string(attemptID)) {
		return nil, ErrPath
	}
	canonical, _, info, err := ResolveRoot(parent)
	if err != nil || !privateStageDir(info) {
		return nil, errors.Join(ErrWorktreeVolumeChanged, err)
	}
	dir := filepath.Join(canonical, "volume-"+string(attemptID))
	if allocate {
		if err := os.Mkdir(dir, 0700); err == nil {
			if err := syncVolumeDirectory(canonical); err != nil {
				return nil, err
			}
		} else if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	info, err = os.Lstat(dir)
	if err != nil || !privateStageDir(info) {
		return nil, errors.Join(ErrWorktreeVolumeChanged, err)
	}
	flags := unix.O_RDWR | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
	if allocate {
		flags |= unix.O_CREAT
	}
	fd, err := unix.Open(filepath.Join(dir, "lock"), flags, 0600)
	if err != nil {
		return nil, errors.Join(ErrWorktreeVolumeUnknown, err)
	}
	lock := os.NewFile(uintptr(fd), filepath.Join(dir, "lock"))
	control := &volumeControl{dir: dir, lock: lock, driver: driver}
	if err := control.loadLocked(attemptID, allocate); err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	return control, nil
}

func (control *volumeControl) loadLocked(attemptID domain.ID, allocate bool) error {
	info, err := control.lock.Stat()
	if err != nil || !privateVolumeFile(info) {
		return errors.Join(ErrWorktreeVolumeChanged, err)
	}
	if err := unix.Flock(int(control.lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			return ErrWorktreeVolumeBusy
		}
		return err
	}
	path := filepath.Join(control.dir, "receipt.json")
	info, err = os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) && allocate {
		entries, err := os.ReadDir(control.dir)
		if err == nil && len(entries) == 1 && entries[0].Name() == "lock" {
			return nil
		}
		return errors.Join(ErrWorktreeVolumeUnknown, err)
	}
	if err != nil || !privateVolumeFile(info) {
		return errors.Join(ErrWorktreeVolumeUnknown, err)
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return errors.Join(ErrWorktreeVolumeChanged, err)
	}
	raw, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil || len(raw) > 4096 || json.Unmarshal(raw, &control.state) != nil {
		return errors.Join(ErrWorktreeVolumeUnknown, err)
	}
	if !control.state.valid(control.dir, attemptID) {
		return ErrWorktreeVolumeChanged
	}
	return nil
}

func (state volumeJournal) valid(dir string, attemptID domain.ID) bool {
	if state.Version != 1 || dir != state.Directory || attemptID != state.AttemptID ||
		len(state.Generation) != 32 || strings.ToLower(state.Generation) != state.Generation || state.Capacity <= 0 {
		return false
	}
	if _, err := hex.DecodeString(state.Generation); err != nil {
		return false
	}
	if checkout := state.Checkout; checkout != nil {
		if state.Phase == WorktreeVolumeCreating || state.Phase == WorktreeVolumeDetached ||
			!commitID.MatchString(checkout.Base) || !filepath.IsAbs(checkout.Source) ||
			filepath.Clean(checkout.Source) != checkout.Source || checkout.SourceIdentity.Inode == 0 || checkout.SourceIdentity.Birth <= 0 ||
			(checkout.Root != (volumeBackingIdentity{}) && (checkout.Root.Inode == 0 || checkout.Root.Birth <= 0)) {
			return false
		}
	}
	if volumeIsFenced(state.Phase) {
		if state.Fence != WorktreeVolumeOrdinaryDetach && state.Fence != WorktreeVolumeObservedDetached {
			return false
		}
	} else if state.Fence != "" {
		return false
	}
	switch state.Phase {
	case WorktreeVolumeCreating:
		return state.Backing == (volumeBackingIdentity{}) && state.UUID == ""
	case WorktreeVolumeDetached:
		return state.Backing.Inode != 0 && state.Backing.Birth > 0 && state.UUID == ""
	case WorktreeVolumeWritable, WorktreeVolumeSealing, WorktreeVolumeSealed, WorktreeVolumeReview:
		return state.Backing.Inode != 0 && state.Backing.Birth > 0 && validAPFSVolumeUUID(state.UUID)
	default:
		return false
	}
}

func privateVolumeFile(info os.FileInfo) bool {
	if info == nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid()) && stat.Nlink == 1
}

func pinVolumeBacking(path string) (volumeBackingIdentity, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return volumeBackingIdentity{}, err
	}
	defer unix.Close(fd)
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return volumeBackingIdentity{}, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 {
		return volumeBackingIdentity{}, ErrWorktreeVolumeChanged
	}
	if err := unix.Fchmod(fd, 0600); err != nil {
		return volumeBackingIdentity{}, err
	}
	pinned := volumeBackingIdentity{Inode: stat.Ino, Birth: stat.Btim.Sec, Nanos: stat.Btim.Nsec}
	observed, err := readVolumeBacking(path)
	if err != nil || observed != pinned {
		return volumeBackingIdentity{}, errors.Join(ErrWorktreeVolumeChanged, err)
	}
	return pinned, nil
}

func readVolumeBacking(path string) (volumeBackingIdentity, error) {
	var stat unix.Stat_t
	if err := unix.Lstat(path, &stat); err != nil {
		return volumeBackingIdentity{}, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0077 != 0 || stat.Uid != uint32(os.Geteuid()) ||
		stat.Nlink != 1 || stat.Ino == 0 || stat.Btim.Sec <= 0 {
		return volumeBackingIdentity{}, ErrWorktreeVolumeChanged
	}
	return volumeBackingIdentity{Inode: stat.Ino, Birth: stat.Btim.Sec, Nanos: stat.Btim.Nsec}, nil
}

func (control *volumeControl) setPhase(phase WorktreeVolumePhase) error {
	previous := control.state.Phase
	control.state.Phase = phase
	if err := control.save(); err != nil {
		control.state.Phase = previous
		return err
	}
	return nil
}

func (control *volumeControl) save() error {
	temp, err := os.CreateTemp(control.dir, "receipt-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	err = json.NewEncoder(temp).Encode(control.state)
	if err == nil {
		err = temp.Sync()
	}
	if err = errors.Join(err, temp.Close()); err != nil {
		return errors.Join(ErrWorktreeVolumeUnknown, err)
	}
	if err := os.Rename(temp.Name(), filepath.Join(control.dir, "receipt.json")); err != nil {
		return errors.Join(ErrWorktreeVolumeUnknown, err)
	}
	return syncVolumeDirectory(control.dir)
}

func syncVolumeDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return errors.Join(ErrWorktreeVolumeUnknown, err)
	}
	if err := errors.Join(dir.Sync(), dir.Close()); err != nil {
		return errors.Join(ErrWorktreeVolumeUnknown, err)
	}
	return nil
}

func volumeSizeArg(size int64) string {
	return strconv.FormatInt(size, 10) + "b"
}
