package service

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"virtagentos/internal/model"
)

var (
	// ErrInvalidFilePath marks a syntactically invalid or traversal path.
	ErrInvalidFilePath = errors.New("非法文件路径")
	// ErrForbiddenFilePath marks a path that escapes the managed root or uses symlinks.
	ErrForbiddenFilePath = errors.New("禁止访问该路径")
)

// FileService implements the Web file manager strictly scoped to /data.
type FileService struct {
	root string // real absolute path of the managed root
}

func NewFileService(root string) *FileService {
	r := strings.TrimSpace(root)
	if r == "" {
		r = "/data"
	}
	r = filepath.Clean(r)
	if !filepath.IsAbs(r) || r == string(filepath.Separator) {
		r = "/data"
	}
	if real, err := filepath.EvalSymlinks(r); err == nil {
		r = real
	} else if abs, aerr := filepath.Abs(r); aerr == nil {
		r = abs
	}
	return &FileService{root: r}
}

func (s *FileService) Root() string { return s.root }

// DiskUsage returns filesystem space usage for a managed directory. The path
// is validated with the same symlink/traversal rules as other file operations.
func (s *FileService) DiskUsage(rel string) (*model.DiskUsage, error) {
	abs, clean, err := s.resolve(rel, true)
	if err != nil {
		return nil, err
	}
	fi, err := os.Lstat(abs)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("%w: %q 不是目录", ErrInvalidFilePath, clean)
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(abs, &st); err != nil {
		return nil, err
	}
	u := &model.DiskUsage{Path: abs}
	u.TotalBytes = st.Blocks * uint64(st.Bsize)
	u.AvailableBytes = st.Bavail * uint64(st.Bsize)
	u.UsedBytes = (st.Blocks - st.Bfree) * uint64(st.Bsize)
	if u.TotalBytes > 0 {
		u.UsagePercent = float64(u.UsedBytes) * 100 / float64(u.TotalBytes)
	}
	return u, nil
}

// CleanRelative validates and normalises a client supplied relative path.
// Absolute paths, backslashes, NUL bytes and any ".." segment are rejected.
func CleanRelative(p string) (string, error) {
	if p == "" {
		return "", nil
	}
	if len(p) > 4096 || strings.ContainsRune(p, 0) || strings.Contains(p, "\\") {
		return "", fmt.Errorf("%w: 路径包含非法字符", ErrInvalidFilePath)
	}
	if strings.HasPrefix(p, "/") || (len(p) >= 2 && p[1] == ':') {
		return "", fmt.Errorf("%w: 只允许 /data 下的相对路径", ErrInvalidFilePath)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", fmt.Errorf("%w: 不允许使用 .. 访问上级目录", ErrInvalidFilePath)
		}
	}
	clean := path.Clean(p)
	if clean == "." {
		clean = ""
	}
	if clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
		return "", fmt.Errorf("%w: 不允许访问 /data 之外的路径", ErrInvalidFilePath)
	}
	return clean, nil
}

// resolve converts a relative path to an absolute path under the managed root
// and refuses to traverse any symbolic link component. When mustExist is true
// a missing final component returns an error wrapping fs.ErrNotExist.
func (s *FileService) resolve(rel string, mustExist bool) (string, string, error) {
	clean, err := CleanRelative(rel)
	if err != nil {
		return "", "", err
	}
	abs := s.root
	if clean != "" {
		abs = filepath.Join(s.root, filepath.FromSlash(clean))
	}
	if r, err := filepath.Rel(s.root, abs); err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) || filepath.IsAbs(r) {
		return "", "", fmt.Errorf("%w: 路径超出 /data 范围", ErrInvalidFilePath)
	}
	if clean == "" {
		if mustExist {
			if _, err := os.Lstat(s.root); err != nil {
				return "", "", err
			}
		}
		return s.root, "", nil
	}
	cur := s.root
	segs := strings.Split(clean, "/")
	for _, seg := range segs {
		cur = filepath.Join(cur, seg)
		fi, lerr := os.Lstat(cur)
		if lerr != nil {
			if errors.Is(lerr, fs.ErrNotExist) && !mustExist {
				// The remaining components do not exist yet; they cannot be symlinks.
				return abs, clean, nil
			}
			if errors.Is(lerr, fs.ErrNotExist) {
				return "", "", fmt.Errorf("路径 %q 不存在: %w", clean, fs.ErrNotExist)
			}
			return "", "", lerr
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return "", "", fmt.Errorf("%w: 不允许通过符号链接访问 %q", ErrForbiddenFilePath, clean)
		}
	}
	return abs, clean, nil
}

func (s *FileService) entry(clean, name string, fi os.FileInfo) model.FileEntry {
	p := clean
	if name != "" {
		if p == "" {
			p = name
		} else {
			p = p + "/" + name
		}
	}
	return model.FileEntry{
		Name:      name,
		Path:      p,
		IsDir:     fi.IsDir(),
		IsSymlink: fi.Mode()&os.ModeSymlink != 0,
		Size:      fi.Size(),
		ModTime:   fi.ModTime(),
	}
}

// List returns the entries of a directory under the managed root.
func (s *FileService) List(rel string) (*model.FileListing, error) {
	abs, clean, err := s.resolve(rel, true)
	if err != nil {
		return nil, err
	}
	fi, err := os.Lstat(abs)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("%w: %q 不是目录", ErrInvalidFilePath, clean)
	}
	des, err := os.ReadDir(abs)
	if err != nil {
		return nil, err
	}
	entries := make([]model.FileEntry, 0, len(des))
	for _, de := range des {
		info, ierr := de.Info()
		if ierr != nil {
			continue
		}
		entries = append(entries, s.entry(clean, de.Name(), info))
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	parent := ""
	if clean != "" {
		parent = path.Dir(clean)
		if parent == "." {
			parent = ""
		}
	}
	var usage *model.DiskUsage
	if du, derr := s.DiskUsage(clean); derr == nil {
		usage = du
	}
	return &model.FileListing{Root: s.root, Path: clean, Parent: parent, Entries: entries, DiskUsage: usage}, nil
}

// Mkdir creates a directory (including missing parents) under the root.
func (s *FileService) Mkdir(rel string) (*model.FileEntry, error) {
	if strings.TrimSpace(rel) == "" {
		return nil, fmt.Errorf("%w: 目录路径不能为空", ErrInvalidFilePath)
	}
	abs, clean, err := s.resolve(rel, false)
	if err != nil {
		return nil, err
	}
	if fi, err := os.Lstat(abs); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: 不允许通过符号链接访问", ErrForbiddenFilePath)
		}
		if !fi.IsDir() {
			return nil, fmt.Errorf("%w: %q 已存在且不是目录", ErrInvalidFilePath, clean)
		}
		return nil, fmt.Errorf("目录 %q 已存在", clean)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	// Ensure the nearest existing ancestor is not a symlink before MkdirAll.
	if err := s.checkAncestors(clean); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, err
	}
	fi, err := os.Lstat(abs)
	if err != nil {
		return nil, err
	}
	e := s.entry(path.Dir(clean), path.Base(clean), fi)
	if e.Path == "." || strings.HasPrefix(e.Path, "./") {
		e.Path = strings.TrimPrefix(e.Path, "./")
	}
	return &e, nil
}

func (s *FileService) checkAncestors(clean string) error {
	if clean == "" {
		return nil
	}
	cur := s.root
	segs := strings.Split(clean, "/")
	for i := 0; i < len(segs)-1; i++ {
		cur = filepath.Join(cur, segs[i])
		fi, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: 不允许通过符号链接访问", ErrForbiddenFilePath)
		}
		if !fi.IsDir() {
			return fmt.Errorf("%w: 上级路径不是目录", ErrInvalidFilePath)
		}
	}
	return nil
}

// Delete removes a file or directory (recursively) under the root.
func (s *FileService) Delete(rel string) error {
	if strings.TrimSpace(rel) == "" {
		return fmt.Errorf("%w: 不能删除 /data 根目录", ErrInvalidFilePath)
	}
	abs, clean, err := s.resolve(rel, true)
	if err != nil {
		return err
	}
	if clean == "" || abs == s.root {
		return fmt.Errorf("%w: 不能删除 /data 根目录", ErrInvalidFilePath)
	}
	return os.RemoveAll(abs)
}

// Rename moves or renames an entry inside the managed root.
func (s *FileService) Rename(fromRel, toRel string) (*model.FileEntry, error) {
	if strings.TrimSpace(fromRel) == "" || strings.TrimSpace(toRel) == "" {
		return nil, fmt.Errorf("%w: 源路径和目标路径不能为空", ErrInvalidFilePath)
	}
	fromAbs, _, err := s.resolve(fromRel, true)
	if err != nil {
		return nil, err
	}
	toAbs, toClean, err := s.resolve(toRel, false)
	if err != nil {
		return nil, err
	}
	if err := s.checkAncestors(toClean); err != nil {
		return nil, err
	}
	parent := filepath.Dir(toAbs)
	pfi, err := os.Lstat(parent)
	if err != nil {
		return nil, fmt.Errorf("目标目录 %q 不存在: %w", path.Dir(toClean), fs.ErrNotExist)
	}
	if !pfi.IsDir() {
		return nil, fmt.Errorf("%w: 目标上级路径不是目录", ErrInvalidFilePath)
	}
	if _, err := os.Lstat(toAbs); err == nil {
		return nil, fmt.Errorf("目标路径 %q 已存在", toClean)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err := os.Rename(fromAbs, toAbs); err != nil {
		return nil, err
	}
	fi, err := os.Lstat(toAbs)
	if err != nil {
		return nil, err
	}
	e := s.entry(path.Dir(toClean), path.Base(toClean), fi)
	if e.Path == "." || strings.HasPrefix(e.Path, "./") {
		e.Path = strings.TrimPrefix(e.Path, "./")
	}
	return &e, nil
}

// SaveFile streams r into dirRel/filename atomically, overwriting an existing
// regular file. Directories and symlinks at the destination are rejected.
func (s *FileService) SaveFile(dirRel, filename string, r io.Reader) (*model.FileEntry, error) {
	if filename == "" || filename == "." || filename == ".." ||
		strings.ContainsAny(filename, "/\\\x00") || len(filename) > 255 {
		return nil, fmt.Errorf("%w: 文件名不合法", ErrInvalidFilePath)
	}
	dirAbs, dirClean, err := s.resolve(dirRel, true)
	if err != nil {
		return nil, err
	}
	dfi, err := os.Lstat(dirAbs)
	if err != nil {
		return nil, err
	}
	if !dfi.IsDir() {
		return nil, fmt.Errorf("%w: 上传目标不是目录", ErrInvalidFilePath)
	}
	dest := filepath.Join(dirAbs, filename)
	if fi, lerr := os.Lstat(dest); lerr == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: 不允许覆盖符号链接", ErrForbiddenFilePath)
		}
		if fi.IsDir() {
			return nil, fmt.Errorf("%w: 目标 %q 是目录", ErrInvalidFilePath, filename)
		}
	} else if !errors.Is(lerr, fs.ErrNotExist) {
		return nil, lerr
	}
	tmp, err := os.CreateTemp(dirAbs, ".virtagent-upload-*")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	// If the file already exists, preserve its mode; new files get 0644.
	mode := os.FileMode(0o644)
	if fi, lerr := os.Lstat(dest); lerr == nil {
		mode = fi.Mode().Perm()
	}
	if err := tmp.Chmod(mode); err != nil {
		cleanup()
		return nil, err
	}
	if _, err := io.Copy(tmp, r); err != nil {
		cleanup()
		return nil, err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return nil, err
	}
	if err := os.Rename(tmpName, dest); err != nil {
		_ = os.Remove(tmpName)
		return nil, err
	}
	fi, err := os.Lstat(dest)
	if err != nil {
		return nil, err
	}
	e := s.entry(dirClean, filename, fi)
	return &e, nil
}

// OpenForDownload resolves an existing regular file under the root and opens
// it for reading. Directories and symlinks are rejected.
func (s *FileService) OpenForDownload(rel string) (*os.File, os.FileInfo, string, string, error) {
	abs, clean, err := s.resolve(rel, true)
	if err != nil {
		return nil, nil, "", "", err
	}
	fi, err := os.Lstat(abs)
	if err != nil {
		return nil, nil, "", "", err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, nil, "", "", fmt.Errorf("%w: 不允许下载符号链接", ErrForbiddenFilePath)
	}
	if fi.IsDir() {
		return nil, nil, "", "", fmt.Errorf("%w: %q 是目录，不能下载", ErrInvalidFilePath, clean)
	}
	if !fi.Mode().IsRegular() {
		return nil, nil, "", "", fmt.Errorf("%w: 只支持下载普通文件", ErrInvalidFilePath)
	}
	f, err := os.Open(abs)
	if err != nil {
		return nil, nil, "", "", err
	}
	return f, fi, path.Base(clean), clean, nil
}

// ISOs discovers .iso files recursively under the managed root.
func (s *FileService) ISOs() ([]model.ISOFile, error) {
	out := []model.ISOFile{}
	root := s.root
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			if errors.Is(werr, fs.ErrNotExist) {
				return fs.SkipDir
			}
			return nil
		}
		if p == root {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			rel, rerr := filepath.Rel(root, p)
			if rerr != nil {
				return fs.SkipDir
			}
			if strings.Count(filepath.ToSlash(rel), "/") >= 4 {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.EqualFold(filepath.Ext(d.Name()), ".iso") {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil || !info.Mode().IsRegular() {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		out = append(out, model.ISOFile{
			Name:    filepath.ToSlash(rel),
			Path:    p,
			Size:    info.Size(),
			ModTime: info.ModTime(),
		})
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

// ResolveISO validates an ISO reference from a VM create request. It accepts
// either a path inside the managed root (absolute /data/... or relative) and
// only regular .iso files that are not symlinks under the managed root.
func (s *FileService) ResolveISO(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", fmt.Errorf("%w: ISO 路径不能为空", ErrInvalidFilePath)
	}
	rel := p
	if strings.HasPrefix(p, "/") {
		cleanAbs := filepath.Clean(p)
		r, err := filepath.Rel(s.root, cleanAbs)
		if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) || filepath.IsAbs(r) {
			return "", fmt.Errorf("%w: ISO 只能位于 %s 目录内", ErrForbiddenFilePath, s.root)
		}
		rel = filepath.ToSlash(r)
	}
	abs, clean, err := s.resolve(rel, true)
	if err != nil {
		return "", err
	}
	fi, err := os.Lstat(abs)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%w: ISO 路径不是普通文件", ErrInvalidFilePath)
	}
	if !strings.EqualFold(filepath.Ext(clean), ".iso") {
		return "", fmt.Errorf("%w: ISO 文件扩展名必须为 .iso", ErrInvalidFilePath)
	}
	return abs, nil
}

// ISOInfo describes an ISO file by absolute path under the managed root.
func (s *FileService) ISOInfo(p string) (*model.ISOFile, error) {
	abs, err := s.ResolveISO(p)
	if err != nil {
		return nil, err
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	rel, _ := filepath.Rel(s.root, abs)
	return &model.ISOFile{Name: filepath.ToSlash(rel), Path: abs, Size: fi.Size(), ModTime: fi.ModTime()}, nil
}

// modTime helper retained for callers that only need a timestamp.
func modTimeOf(fi os.FileInfo) time.Time {
	if fi == nil {
		return time.Time{}
	}
	return fi.ModTime()
}
