package codemode

import (
	"crypto/sha256"
	"encoding/json"
	"maps"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nex-harness/nex/pkg/store"
)

// Names in local config files are scoped to the workspace that supplied them.
// Separate credential sets (e.g. chat and cron) cannot share a live process.
type workspaceKey struct {
	path string
	env  [32]byte
}
type workspaceView struct {
	pool      *Pool
	users     int
	idleSince time.Time
}

func (p *Pool) scoped(ws string) *Pool {
	if ws == "" {
		return p
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if view := p.views[workspaceKey{path: store.NormalizeWorkspaceKey(ws)}]; view != nil {
		return view.pool
	}
	return p
}

// BindWorkspace refreshes the complete local discovery snapshot, including an
// empty result when a local config was removed. The root owns the idle reaper.
func (p *Pool) BindWorkspace(ws string, discovered []DiscoveredMCPServer, env map[string]string) (*Pool, func()) {
	key := workspaceKey{path: store.NormalizeWorkspaceKey(ws)}
	if len(env) > 0 {
		b, _ := json.Marshal(env)
		key.env = sha256.Sum256(b)
	}
	p.mu.Lock()
	if p.views == nil {
		p.views = make(map[workspaceKey]*workspaceView)
	}
	v := p.views[key]
	if v == nil {
		child := newPool(p.remoteCaller)
		child.connectFn = p.connectFn
		child.extraEnv = maps.Clone(env)
		child.closed = p.closed
		v = &workspaceView{pool: child}
		if !p.closed {
			p.views[key] = v
		}
	}
	v.users++
	child := v.pool
	child.mu.Lock()
	child.customLocal = maps.Clone(p.customLocal)
	for ns := range child.customLocal {
		child.clearNamespaceCatalogLocked(ns)
	}
	for _, t := range p.catalog {
		if _, ok := p.customLocal[t.Namespace]; ok {
			child.catalog = append(child.catalog, t)
		}
	}
	child.visibilityRules = cloneMCPVisibilityRules(p.visibilityRules)
	child.discovered = make(map[string]DiscoveredMCPServer, len(discovered))
	for _, d := range discovered {
		child.discovered[d.Name] = d
	}
	stale := child.syncLocked(p.configured)
	child.mu.Unlock()
	p.mu.Unlock()
	closeSessions(stale)
	return child, sync.OnceFunc(func() { p.mu.Lock(); v.users--; v.idleSince = time.Now(); p.mu.Unlock() })
}

func closeSessions(stale []*mcp.ClientSession) {
	for _, s := range stale {
		_ = s.Close()
	}
}
