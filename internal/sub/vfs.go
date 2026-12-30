package sub

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	stdpath "path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/net"
	"github.com/OpenListTeam/OpenList/v4/internal/stream"
	"github.com/OpenListTeam/OpenList/v4/pkg/http_range"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
)

const MaxSubFileBytes int64 = 20 << 20 // 20 MB

// VFSStore abstracts OpenList VFS file operations for testability.
type VFSStore interface {
	Stat(ctx context.Context, vfsPath string) (size int64, modTime time.Time, exists bool, err error)
	ReadFile(ctx context.Context, vfsPath string, maxBytes int64) ([]byte, time.Time, error)
	WriteFile(ctx context.Context, vfsPath string, data []byte, mimeType string) error
}

type OpenListVFSStore struct{}

func (OpenListVFSStore) Stat(ctx context.Context, vfsPath string) (int64, time.Time, bool, error) {
	clean := utils.FixAndCleanPath(strings.TrimSpace(vfsPath))
	if clean == "/" {
		return 0, time.Time{}, false, errors.New("文件路径不能为根目录 /")
	}
	obj, err := fs.Get(ctx, clean, &fs.GetArgs{NoLog: true})
	if err != nil {
		if errs.IsObjectNotFound(err) {
			return 0, time.Time{}, false, nil
		}
		return 0, time.Time{}, false, err
	}
	if obj == nil || obj.IsDir() {
		return 0, time.Time{}, false, nil
	}
	return obj.GetSize(), obj.ModTime(), true, nil
}

func (OpenListVFSStore) ReadFile(ctx context.Context, vfsPath string, maxBytes int64) ([]byte, time.Time, error) {
	clean := utils.FixAndCleanPath(strings.TrimSpace(vfsPath))
	if clean == "/" {
		return nil, time.Time{}, errors.New("文件路径不能为根目录 /")
	}
	if maxBytes <= 0 {
		maxBytes = MaxSubFileBytes
	}
	link, file, err := fs.Link(ctx, clean, model.LinkArgs{})
	if err != nil {
		return nil, time.Time{}, err
	}
	defer link.Close()

	if file == nil {
		return nil, time.Time{}, errs.ObjectNotFound
	}
	modTime := file.ModTime()
	size := link.ContentLength
	if size <= 0 {
		size = file.GetSize()
	}
	if size > maxBytes {
		return nil, modTime, fmt.Errorf("文件过大 (%d 字节)，超过上限 %d 字节", size, maxBytes)
	}
	if size == 0 {
		return []byte{}, modTime, nil
	}

	if size > 0 {
		if rr, rrErr := stream.GetRangeReaderFromLink(size, link); rrErr == nil {
			if rc, readErr := rr.RangeRead(ctx, http_range.Range{Length: size}); readErr == nil {
				defer rc.Close()
				data, err := readAllWithLimit(rc, maxBytes)
				return data, modTime, err
			}
		}
	}

	if link.URL != "" {
		res, err := net.RequestHttp(ctx, http.MethodGet, link.Header, link.URL)
		if err != nil {
			return nil, modTime, err
		}
		defer res.Body.Close()
		data, err := readAllWithLimit(res.Body, maxBytes)
		return data, modTime, err
	}
	return nil, modTime, errors.New("无法读取 VFS 文件内容")
}

func (OpenListVFSStore) WriteFile(ctx context.Context, vfsPath string, data []byte, mimeType string) error {
	clean := utils.FixAndCleanPath(strings.TrimSpace(vfsPath))
	if clean == "/" {
		return errors.New("文件路径不能为根目录 /")
	}
	dir, name := stdpath.Split(clean)
	dir = utils.FixAndCleanPath(dir)
	if name == "" || name == "." || name == ".." {
		return fmt.Errorf("无效的文件名: %s", vfsPath)
	}
	if dir != "/" {
		if err := fs.MakeDir(ctx, dir); err != nil {
			return fmt.Errorf("创建目录 %s 失败: %w", dir, err)
		}
	}
	if mimeType == "" {
		mimeType = utils.GetMimeType(name)
	}
	fileStream := &stream.FileStream{
		Ctx: ctx,
		Obj: &model.Object{
			Name:     name,
			Size:     int64(len(data)),
			Modified: time.Now(),
		},
		Reader:   bytes.NewReader(data),
		Mimetype: mimeType,
	}
	return fs.PutDirectly(ctx, dir, fileStream, true)
}

func readAllWithLimit(r io.Reader, maxBytes int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("内容超过大小上限 %d 字节", maxBytes)
	}
	return data, nil
}

const (
	snapshotBaselineName = "baseline.dat"
	snapshotLatestName   = "latest.dat"
)

func (s *Service) ruleSnapshotDir(ruleID uint) string {
	root := s.snapshotDir
	if root == "" {
		root = filepath.Join(conf.DataDir, "sub_snapshots")
	}
	return filepath.Join(root, strconv.FormatUint(uint64(ruleID), 10))
}

func (s *Service) ReadSnapshot(ruleID uint, name string) ([]byte, error) {
	p := filepath.Join(s.ruleSnapshotDir(ruleID), name)
	return os.ReadFile(p)
}

func (s *Service) WriteSnapshot(ruleID uint, name string, data []byte) error {
	dir := s.ruleSnapshotDir(ruleID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	dst := filepath.Join(dir, name)
	tmp, err := os.CreateTemp(dir, name+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func (s *Service) PromoteLatestToBaseline(ruleID uint) error {
	latest, err := s.ReadSnapshot(ruleID, snapshotLatestName)
	if err != nil {
		return err
	}
	return s.WriteSnapshot(ruleID, snapshotBaselineName, latest)
}

func (s *Service) RemoveSnapshots(ruleID uint) error {
	err := os.RemoveAll(s.ruleSnapshotDir(ruleID))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
