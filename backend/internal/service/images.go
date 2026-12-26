package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"virtagentos/internal/model"
	"virtagentos/internal/util"
)

type ImageService struct {
	app    *App
	mu     sync.Mutex
	images map[string]*model.Image
}

func NewImageService(app *App) *ImageService {
	s := &ImageService{app: app, images: map[string]*model.Image{}}
	s.load()
	return s
}

func (s *ImageService) load() {
	entries, err := os.ReadDir(s.app.Cfg.ImageDir())
	if err != nil {
		return
	}
	for _, en := range entries {
		if en.IsDir() || filepath.Ext(en.Name()) != ".json" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.app.Cfg.ImageDir(), en.Name()))
		if err != nil {
			continue
		}
		var img model.Image
		if json.Unmarshal(b, &img) == nil && img.ID != "" {
			cp := img
			s.images[img.ID] = &cp
		}
	}
}

func cloneImage(img *model.Image) *model.Image {
	if img == nil {
		return nil
	}
	b, _ := json.Marshal(img)
	var out model.Image
	_ = json.Unmarshal(b, &out)
	return &out
}

func (s *ImageService) saveLocked(img *model.Image) error {
	cp := cloneImage(img)
	cp.References = nil
	b, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.app.Cfg.ImageDir(), img.ID+".json"), b, 0o644)
}

func (s *ImageService) Delete(id string) error {
	img, err := s.Resolve(id)
	if err != nil {
		return err
	}
	refs := s.app.VMs.ReferencesToImage(img.ID)
	if len(refs) > 0 {
		names := make([]string, 0, len(refs))
		for _, r := range refs {
			names = append(names, r.VMName)
		}
		return fmt.Errorf("镜像仍被虚拟机引用，无法删除: %s", strings.Join(names, ", "))
	}
	s.mu.Lock()
	delete(s.images, img.ID)
	s.mu.Unlock()
	_ = os.Remove(img.Path)
	_ = os.Remove(filepath.Join(s.app.Cfg.ImageDir(), img.ID+".json"))
	return nil
}

func (s *ImageService) Resolve(idOrName string) (*model.Image, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if img, ok := s.images[idOrName]; ok {
		return s.withRefsLocked(cloneImage(img)), nil
	}
	for _, img := range s.images {
		if img.Name == idOrName {
			return s.withRefsLocked(cloneImage(img)), nil
		}
	}
	return nil, fmt.Errorf("镜像 %q 不存在", idOrName)
}

func (s *ImageService) withRefsLocked(img *model.Image) *model.Image {
	if img == nil {
		return nil
	}
	img.References = s.app.VMs.ReferencesToImage(img.ID)
	return img
}

func (s *ImageService) List() []*model.Image {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*model.Image, 0, len(s.images))
	for _, img := range s.images {
		out = append(out, s.withRefsLocked(cloneImage(img)))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

type qemuImgInfo struct {
	Format        string `json:"format"`
	VirtualSize   int64  `json:"virtual-size"`
	ActualSize    int64  `json:"actual-size"`
	ClusterSize   int64  `json:"cluster-size"`
	BackingFile   string `json:"backing-filename"`
	FormatSpecific struct {
		Type string `json:"type"`
		Data struct {
			Compat      string `json:"compat"`
			RefCount    int    `json:"refcount"`
			Corruptions int    `json:"corruptions"`
		} `json:"data"`
	} `json:"format-specific"`
}

func (s *ImageService) qemuInfo(path string) (*qemuImgInfo, error) {
	return runQemuInfo(context.Background(), s.app.Cfg.QemuImg, path)
}

func runQemuInfo(ctx context.Context, qemuImg, path string) (*qemuImgInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, qemuImg, "info", "--output=json", path)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("qemu-img info 失败: %v: %s", err, strings.TrimSpace(string(out)))
	}
	var info qemuImgInfo
	if err := json.Unmarshal(out, &info); err != nil {
		return nil, fmt.Errorf("解析 qemu-img info 输出失败: %w", err)
	}
	return &info, nil
}

func fileSHA256(ctx context.Context, path string, progress func(int, string)) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	h := sha256.New()
	buf := make([]byte, 1024*1024)
	var done int64
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		default:
		}
		n, rerr := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
			done += int64(n)
			if progress != nil && st.Size() > 0 {
				pct := int(10 + done*80/st.Size())
				if pct > 90 {
					pct = 90
				}
				progress(pct, fmt.Sprintf("校验文件 %s / %s", util.HumanBytes(done), util.HumanBytes(st.Size())))
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", rerr
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (s *ImageService) nameExistsLocked(name string) bool {
	for _, img := range s.images {
		if img.Name == name {
			return true
		}
	}
	return false
}

// Import ingests a local qcow2 file (upload temp file or host path) into the image store.
// When keepSource is true the source file is copied and preserved; otherwise it is moved.
func (s *ImageService) Import(ctx context.Context, srcPath, name, description string, keepSource bool, h *TaskHandle) (*model.Image, error) {
	srcPath = filepath.Clean(srcPath)
	fi, err := os.Stat(srcPath)
	if err != nil {
		return nil, fmt.Errorf("源镜像文件不存在: %w", err)
	}
	if fi.IsDir() {
		return nil, errors.New("源路径是目录，不能导入为镜像")
	}
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(srcPath), filepath.Ext(srcPath))
		if strings.HasPrefix(name, "upload-") {
			suffix := strings.TrimPrefix(name, "upload-")
			if len(suffix) > 8 {
				suffix = suffix[:8]
			}
			if suffix == "" {
				suffix = "import"
			}
			name = "image-" + suffix
		}
	}
	h.Update(8, "检查 qcow2 镜像格式")
	info, err := s.qemuInfo(srcPath)
	if err != nil {
		return nil, err
	}
	if info.Format != "qcow2" {
		return nil, fmt.Errorf("仅支持 qcow2 镜像，当前文件格式为 %q", info.Format)
	}
	id := util.NewUUID()
	dst := filepath.Join(s.app.Cfg.ImageDir(), id+".qcow2")
	h.Update(12, "计算 SHA-256 校验和")
	sum, err := fileSHA256(ctx, srcPath, h.Update)
	if err != nil {
		return nil, fmt.Errorf("计算校验和失败: %w", err)
	}
	h.Update(92, "归档镜像文件")
	if keepSource {
		if cerr := copyFile(srcPath, dst); cerr != nil {
			return nil, fmt.Errorf("保存镜像文件失败: %w", cerr)
		}
	} else if err := moveFile(srcPath, dst); err != nil {
		if cerr := copyFile(srcPath, dst); cerr != nil {
			return nil, fmt.Errorf("保存镜像文件失败: %w", cerr)
		}
		_ = os.Remove(srcPath)
	}
	st, err := os.Stat(dst)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.nameExistsLocked(name) {
		s.mu.Unlock()
		_ = os.Remove(dst)
		return nil, fmt.Errorf("镜像名称 %q 已存在", name)
	}
	now := time.Now()
	img := &model.Image{
		ID:                id,
		Name:              name,
		Format:            "qcow2",
		Path:              dst,
		SizeBytes:         st.Size(),
		VirtualSizeBytes:  info.VirtualSize,
		SHA256:            sum,
		Description:       description,
		CreatedAt:         now,
		VerifiedAt:        &now,
		VerificationState: "ok",
	}
	s.images[id] = img
	err = s.saveLocked(img)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return cloneImage(img), nil
}

func (s *ImageService) Verify(id string) (*model.ImageVerifyResult, error) {
	img, err := s.Resolve(id)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	res := &model.ImageVerifyResult{ImageID: img.ID, OK: false, CheckedAt: now}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	// -U allows checking an image that may be in use by a running guest.
	cmd := exec.CommandContext(ctx, s.app.Cfg.QemuImg, "check", "-U", "--output=json", img.Path)
	out, runErr := cmd.CombinedOutput()
	checkOut := strings.TrimSpace(string(out))
	res.QemuImgCheck = checkOut
	var chk struct {
		Corruptions int `json:"corruptions"`
		Leaks       int `json:"leaks"`
		CheckErrors int `json:"check-errors"`
	}
	_ = json.Unmarshal(out, &chk)
	qemuOK := runErr == nil && chk.Corruptions == 0 && chk.CheckErrors == 0
	if runErr != nil {
		res.Details = append(res.Details, fmt.Sprintf("qemu-img check 返回错误: %v", runErr))
	}
	if chk.Corruptions > 0 {
		res.Details = append(res.Details, fmt.Sprintf("发现 %d 处损坏", chk.Corruptions))
	}
	if chk.Leaks > 0 {
		res.Details = append(res.Details, fmt.Sprintf("发现 %d 处泄漏簇", chk.Leaks))
	}
	sum, serr := fileSHA256(ctx, img.Path, nil)
	if serr != nil {
		res.Details = append(res.Details, "计算校验和失败: "+serr.Error())
	}
	res.ChecksumOK = serr == nil && sum == img.SHA256
	if !res.ChecksumOK && serr == nil {
		res.Details = append(res.Details, fmt.Sprintf("SHA-256 不匹配: 期望 %s，实际 %s", img.SHA256, sum))
	}
	res.OK = qemuOK && res.ChecksumOK
	s.mu.Lock()
	if cur, ok := s.images[img.ID]; ok {
		cur.VerifiedAt = &now
		if res.OK {
			cur.VerificationState = "ok"
		} else {
			cur.VerificationState = "failed"
		}
		_ = s.saveLocked(cur)
	}
	s.mu.Unlock()
	if res.Details == nil {
		res.Details = []string{}
	}
	return res, nil
}

func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	return errors.New("rename failed")
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}
