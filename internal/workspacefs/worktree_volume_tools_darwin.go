package workspacefs

import (
	"context"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	worktreeVolumeHdiutil  = "/usr/bin/hdiutil"
	worktreeVolumeDiskutil = "/usr/sbin/diskutil"
)

var worktreeVolumeDevice = regexp.MustCompile(`^/dev/disk[0-9]+s[0-9]+$`)

type darwinWorktreeVolumeDriver struct {
	run func(context.Context, string, string, ...string) ([]byte, error)
}

func runWorktreeVolumeTool(ctx context.Context, hostDir, tool string, arguments ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, tool, arguments...)
	cmd.Dir = hostDir
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin", "LC_ALL=C", "HOME=" + hostDir, "TMPDIR=" + hostDir}
	return cmd.Output()
}

func (driver darwinWorktreeVolumeDriver) create(ctx context.Context, image, label string, capacity int64) error {
	_, err := driver.run(ctx, filepath.Dir(image), worktreeVolumeHdiutil, "create", "-size", volumeSizeArg(capacity),
		"-type", "SPARSE", "-fs", "Case-sensitive APFS", "-nospotlight", "-volname", label, image)
	return err
}

func (driver darwinWorktreeVolumeDriver) attach(ctx context.Context, image, mount string, readonly bool) error {
	args := []string{"attach", "-plist", "-mountpoint", mount, "-nobrowse", "-noautoopen"}
	if readonly {
		args = append(args, "-readonly")
	}
	_, err := driver.run(ctx, filepath.Dir(image), worktreeVolumeHdiutil, append(args, image)...)
	return err
}

func (driver darwinWorktreeVolumeDriver) detach(ctx context.Context, mount string) error {
	_, err := driver.run(ctx, filepath.Dir(mount), worktreeVolumeHdiutil, "detach", mount)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == int(unix.EBUSY) {
		return ErrWorktreeVolumeBusy
	}
	return err
}

type volumeAttachment struct {
	path   string
	device string
}

func (driver darwinWorktreeVolumeDriver) observe(ctx context.Context, volume WorktreeVolume) (WorktreeVolumeMount, string, error) {
	host := filepath.Dir(volume.ImagePath)
	output, err := driver.run(ctx, host, worktreeVolumeHdiutil, "info", "-plist")
	if err != nil {
		return "", "", err
	}
	attachment, err := findVolumeAttachment(output, volume)
	if err != nil {
		return "", "", err
	}
	for _, path := range []string{volume.WritablePath, volume.ReviewPath} {
		if path != attachment.path {
			if err := verifyVolumeSlotUnmounted(path); err != nil {
				return "", "", err
			}
		}
	}
	if attachment.path == "" {
		return WorktreeVolumeNotMounted, "", nil
	}
	mount, err := checkVolumeMount(attachment)
	if err != nil {
		return "", "", err
	}
	if (attachment.path == volume.ReviewPath) != (mount == WorktreeVolumeReadMount) {
		return "", "", ErrWorktreeVolumeChanged
	}
	output, err = driver.run(ctx, host, worktreeVolumeDiskutil, "info", "-plist", attachment.path)
	if err != nil {
		return "", "", err
	}
	uuid, err := checkedVolumeUUID(output, attachment, volumeLabel(volume))
	if err != nil {
		return "", "", err
	}
	return mount, uuid, nil
}

func findVolumeAttachment(blob []byte, target WorktreeVolume) (volumeAttachment, error) {
	root, err := parseVolumePlist(blob)
	if err != nil {
		return volumeAttachment{}, err
	}
	images, present := root["images"]
	if !present || images.XMLName.Local != "array" {
		return volumeAttachment{}, ErrWorktreeVolumeUnknown
	}
	attached := false
	var match volumeAttachment
	for _, item := range images.Children {
		entry, err := item.dict()
		if err != nil {
			return volumeAttachment{}, err
		}
		volumePath := entry.text("image-path")
		ours := volumePath == target.ImagePath
		if ours {
			if attached {
				return volumeAttachment{}, ErrWorktreeVolumeChanged
			}
			attached = true
		}
		entities, ok := entry["system-entities"]
		if !ok || entities.XMLName.Local != "array" {
			return volumeAttachment{}, ErrWorktreeVolumeUnknown
		}
		for _, item := range entities.Children {
			entity, err := item.dict()
			if err != nil {
				return volumeAttachment{}, err
			}
			path := entity.text("mount-point")
			if path == "" {
				continue
			}
			wanted := path == target.WritablePath || path == target.ReviewPath
			if ours != wanted || (ours && match.path != "") {
				return volumeAttachment{}, ErrWorktreeVolumeChanged
			}
			if ours {
				device := entity.text("dev-entry")
				if !worktreeVolumeDevice.MatchString(device) {
					return volumeAttachment{}, ErrWorktreeVolumeChanged
				}
				match = volumeAttachment{path: path, device: device}
			}
		}
	}
	if attached && match.path == "" {
		return volumeAttachment{}, ErrWorktreeVolumeUnknown
	}
	return match, nil
}

func verifyVolumeSlotUnmounted(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() {
		return errors.Join(ErrWorktreeVolumeChanged, err)
	}
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return err
	}
	if unix.ByteSliceToString(stat.Mntonname[:]) == path {
		return ErrWorktreeVolumeChanged
	}
	return nil
}

func checkVolumeMount(attachment volumeAttachment) (WorktreeVolumeMount, error) {
	fd, err := unix.Open(attachment.path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", err
	}
	defer unix.Close(fd)
	var stat unix.Statfs_t
	if err := unix.Fstatfs(fd, &stat); err != nil {
		return "", err
	}
	if unix.ByteSliceToString(stat.Mntonname[:]) != attachment.path ||
		unix.ByteSliceToString(stat.Mntfromname[:]) != attachment.device ||
		unix.ByteSliceToString(stat.Fstypename[:]) != "apfs" {
		return "", ErrWorktreeVolumeChanged
	}
	if stat.Flags&unix.MNT_RDONLY != 0 {
		return WorktreeVolumeReadMount, nil
	}
	return WorktreeVolumeWriteMount, nil
}

func checkedVolumeUUID(blob []byte, attachment volumeAttachment, label string) (string, error) {
	info, err := parseVolumePlist(blob)
	if err != nil {
		return "", err
	}
	uuid := strings.ToUpper(info.text("VolumeUUID"))
	if !validAPFSVolumeUUID(uuid) || info.text("VolumeName") != label ||
		info.text("MountPoint") != attachment.path || info.text("DeviceNode") != attachment.device ||
		info.text("FilesystemType") != "apfs" {
		return "", ErrWorktreeVolumeChanged
	}
	return uuid, nil
}

func validAPFSVolumeUUID(value string) bool {
	if len(value) != 36 || value[8] != '-' || value[13] != '-' || value[18] != '-' || value[23] != '-' {
		return false
	}
	body := strings.ReplaceAll(value, "-", "")
	_, err := hex.DecodeString(body)
	return err == nil && len(body) == 32 && body != strings.Repeat("0", 32)
}

type volumePlistNode struct {
	XMLName  xml.Name
	Text     string            `xml:",chardata"`
	Children []volumePlistNode `xml:",any"`
}

type volumePlistDict map[string]volumePlistNode

func parseVolumePlist(blob []byte) (volumePlistDict, error) {
	var root volumePlistNode
	if err := xml.Unmarshal(blob, &root); err != nil {
		return nil, errors.Join(ErrWorktreeVolumeUnknown, err)
	}
	if root.XMLName.Local != "plist" || len(root.Children) != 1 {
		return nil, ErrWorktreeVolumeUnknown
	}
	return root.Children[0].dict()
}

func (node volumePlistNode) dict() (volumePlistDict, error) {
	if node.XMLName.Local != "dict" || len(node.Children)%2 != 0 {
		return nil, ErrWorktreeVolumeUnknown
	}
	dict := make(volumePlistDict, len(node.Children)/2)
	for index := 0; index < len(node.Children); index += 2 {
		key := node.Children[index]
		_, duplicate := dict[key.Text]
		if key.XMLName.Local != "key" || duplicate {
			return nil, fmt.Errorf("%w：卷登记格式不符", ErrWorktreeVolumeUnknown)
		}
		dict[key.Text] = node.Children[index+1]
	}
	return dict, nil
}

func (dict volumePlistDict) text(key string) string {
	value := dict[key]
	if value.XMLName.Local != "string" {
		return ""
	}
	return value.Text
}
