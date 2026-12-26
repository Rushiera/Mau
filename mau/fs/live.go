package fs

import "sync"

// RootsSlot 是热更新的受控根表槽——服务持它而不是裸切片（并发安全读 + 单点替换）。
//
// 用途：宿主受控根保存 / 受控根外地址登记后立即生效（不重启）——各执行服务持同一套根表语义，
// 经 SetRoots 替换槽内快照，读侧每次取当前快照。
type RootsSlot struct {
	mu    sync.RWMutex
	roots []Root
}

// NewRootsSlot 构造根表槽（拷贝入参——调用方后续改原切片不影响槽内）。
func NewRootsSlot(roots []Root) *RootsSlot {
	return &RootsSlot{roots: append([]Root(nil), roots...)}
}

// Snapshot 返回当前根表副本（nil 槽 / 空表 → nil）。
func (s *RootsSlot) Snapshot() []Root {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.roots) == 0 {
		return nil
	}
	out := make([]Root, len(s.roots))
	copy(out, s.roots)
	return out
}

// Replace 热替换根表（拷贝入参）。
func (s *RootsSlot) Replace(roots []Root) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.roots = append([]Root(nil), roots...)
	s.mu.Unlock()
}

// RootList 返回当前受控根表快照（热更新 / 静态统一读口——外部包用）。
func (s *Service) RootList() []Root { return s.rootList() }

// BasePath 返回当前相对路径基准（热更新安全读口）。
func (s *Service) BasePath() string { return s.basePath() }

// RecyclePath 返回当前回收站落点（热更新安全读口）。
func (s *Service) RecyclePath() string { return s.recyclePath() }

// WritableOnly 过滤出可写受控根（writable=true 且 path 非空）——各执行服务的统一过滤口径。
func WritableOnly(roots []Root) []Root {
	writable := make([]Root, 0, len(roots))
	for _, root := range roots {
		if !root.Writable || root.Path == "" {
			continue
		}
		writable = append(writable, root)
	}
	return writable
}
