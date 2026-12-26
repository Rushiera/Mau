package config

import (
	"path/filepath"
	"testing"
)

// TestWorkspaceReplaceRoots 热替换快照语义——RootsSnapshot 副本 / FSRoots 跟随 / nil 安全。
func TestWorkspaceReplaceRoots(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a")
	b := filepath.Join(dir, "b")
	w := &WorkspaceConfig{Roots: []RootEntry{{ID: "workspace", Path: a, Writable: true}}}

	snap := w.RootsSnapshot()
	snap[0].Path = "mutated"
	if got := w.RootsSnapshot(); len(got) != 1 || got[0].Path != a {
		t.Fatalf("RootsSnapshot 应是副本（修改不回写本体）: %+v", got)
	}

	w.ReplaceRoots([]RootEntry{
		{ID: "workspace", Path: b, Writable: true},
		{ID: "ext", Path: dir, Writable: false},
	})
	got := w.RootsSnapshot()
	if len(got) != 2 || got[0].Path != b || got[1].ID != "ext" {
		t.Fatalf("ReplaceRoots 未生效: %+v", got)
	}
	roots := w.FSRoots()
	if len(roots) != 2 || roots[0].Path != b || roots[1].ID != "ext" || roots[1].Writable {
		t.Fatalf("FSRoots 未跟随热替换: %+v", roots)
	}

	var nilCfg *WorkspaceConfig
	if nilCfg.RootsSnapshot() != nil {
		t.Fatal("nil 配置快照应为 nil")
	}
	nilCfg.ReplaceRoots(nil) // nil 安全——不 panic
}
