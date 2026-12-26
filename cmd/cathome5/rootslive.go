package main

import (
	"sync"

	"cathome5/mau/fs"
)

// rootsLive 是受控根热更新的扇出面——受控根保存 / 受控根外地址登记后，
// 把新根表广播给全部持根表快照的运行面（文件服务 / 各执行服务 / 每猫根表 / 依赖探测）。
//
// 用法：装配期 Add 各消费面的 SetRoots 闭包；写面成功后 main 的 applyRootsLive 调 Apply。
type rootsLive struct {
	// mu 保护 setters 列表（装配期与广播期互斥）
	mu sync.Mutex
	// setters 根表消费面（每个接收当前全量根表快照）
	setters []func([]fs.Root)
}

// Add 登记一个根表消费面（nil 安全；nil 回调忽略）。
func (l *rootsLive) Add(set func([]fs.Root)) {
	if l == nil || set == nil {
		return
	}
	l.mu.Lock()
	l.setters = append(l.setters, set)
	l.mu.Unlock()
}

// Apply 广播全量受控根表——逐个调用已登记消费面（快照遍历，调用期间不持锁）。
func (l *rootsLive) Apply(roots []fs.Root) {
	if l == nil {
		return
	}
	l.mu.Lock()
	list := make([]func([]fs.Root), len(l.setters))
	copy(list, l.setters)
	l.mu.Unlock()
	for _, set := range list {
		set(roots)
	}
}
