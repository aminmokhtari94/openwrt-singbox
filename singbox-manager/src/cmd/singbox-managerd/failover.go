package main

import (
	"context"
	"log"
	"sort"
	"time"

	managerconfig "github.com/openwrt-singbox/singbox-manager/internal/config"
	"github.com/openwrt-singbox/singbox-manager/internal/health"
	"github.com/openwrt-singbox/singbox-manager/internal/render"
	"github.com/openwrt-singbox/singbox-manager/internal/runtime"
)

// Failover watchdog tuning. A manual/selector group pins one node; when that
// node dies every proxied flow — and the DNS that detours through the proxy —
// dies with it, taking the whole LAN down. The watchdog probes the selected node
// on a short interval and, after failoverMisses consecutive failures, sweeps the
// group and switches to the fastest node that genuinely works.
const (
	failoverStartDelay    = 45 * time.Second // let the supervisor bring sing-box up after boot
	failoverCheckInterval = 2 * time.Minute
	failoverMisses        = 2
	// failoverSweepBackoff spaces out full sweeps when no node works (WAN down,
	// subscription dead) so a router is not probing 30 nodes every interval.
	failoverSweepBackoff = 10 * time.Minute
)

func startFailoverWatchdog(configPath string) {
	go func() {
		time.Sleep(failoverStartDelay)
		misses := 0
		var lastSweep time.Time
		for {
			misses, lastSweep = failoverTick(configPath, misses, lastSweep, time.Now())
			time.Sleep(failoverCheckInterval)
		}
	}()
}

// failoverTick runs one watchdog round and returns the updated miss counter
// and the time of the last full sweep.
func failoverTick(configPath string, misses int, lastSweep time.Time, now time.Time) (int, time.Time) {
	cfg, err := managerconfig.Load(configPath)
	if err != nil {
		log.Printf("failover check skipped: %v", err)
		return misses, lastSweep
	}
	if !failoverApplies(*cfg) || managedRuntimePID(runtime.DefaultPaths) == 0 {
		return 0, lastSweep
	}
	group := cfg.ActiveGroup()
	opts := probeOptions(*cfg, "")
	ctx := context.Background()

	current := cfg.ActiveNode()
	if current != nil && current.Enabled {
		result := health.ProbeNodes(ctx, opts, []managerconfig.Node{*current})[current.ID]
		if result.Health == "ok" {
			return 0, lastSweep
		}
		misses++
		log.Printf("failover: selected node %s failed probe (%d/%d): %s", current.ID, misses, failoverMisses, result.Error)
		if misses < failoverMisses {
			return misses, lastSweep
		}
	}
	// No usable selection (missing/disabled node) or it failed repeatedly.
	if !lastSweep.IsZero() && now.Sub(lastSweep) < failoverSweepBackoff {
		return misses, lastSweep
	}
	lastSweep = now

	candidates := failoverCandidates(*cfg, *group)
	if len(candidates) == 0 {
		log.Printf("failover: no other enabled node in group %s", group.ID)
		return misses, lastSweep
	}
	results := health.ProbeNodes(ctx, opts, candidates)
	states := map[string]managerconfig.HealthState{}
	for id, r := range results {
		states[id] = managerconfig.HealthState{Health: r.Health, LatencyMS: r.LatencyMS}
	}
	_ = managerconfig.UpdateHealth(configPath, states, nil, nil)

	best := pickFastest(candidates, results)
	if best == "" {
		log.Printf("failover: none of %d nodes in group %s works; keeping %s", len(candidates), group.ID, group.SelectedNode)
		return misses, lastSweep
	}
	if err := managerconfig.SelectNode(configPath, group.ID, best); err != nil {
		log.Printf("failover: select %s failed: %v", best, err)
		return misses, lastSweep
	}
	fresh, err := managerconfig.Load(configPath)
	if err != nil {
		log.Printf("failover: reload skipped: %v", err)
		return misses, lastSweep
	}
	if _, err := runtime.Control(*fresh, runtime.ActionReload, runtime.DefaultPaths, render.Render); err != nil {
		log.Printf("failover: reload after switching to %s failed: %v", best, err)
		return misses, lastSweep
	}
	log.Printf("failover: switched group %s from %s to %s (%d ms)", group.ID, group.SelectedNode, best, results[best].LatencyMS)
	return 0, time.Time{}
}

// failoverApplies reports whether the active group pins a single node. urltest
// and load-balance groups already fail over inside sing-box.
func failoverApplies(cfg managerconfig.Config) bool {
	if !cfg.Manager.Active() {
		return false
	}
	group := cfg.ActiveGroup()
	if group == nil || !group.Enabled {
		return false
	}
	return group.Strategy == "manual" || group.Strategy == "selector" || group.Strategy == ""
}

// failoverCandidates lists the enabled nodes the group may use, other than the
// current selection.
func failoverCandidates(cfg managerconfig.Config, group managerconfig.Group) []managerconfig.Node {
	nodes := []managerconfig.Node{}
	for _, node := range cfg.Nodes {
		if !node.Enabled || node.ID == group.SelectedNode || !nodeAvailableForGroup(node, group) {
			continue
		}
		nodes = append(nodes, node)
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	return nodes
}

// pickFastest returns the ID of the lowest-latency node that probed ok, or "".
func pickFastest(nodes []managerconfig.Node, results map[string]health.EndpointResult) string {
	best, bestMS := "", 0
	for _, node := range nodes {
		r, ok := results[node.ID]
		if !ok || r.Health != "ok" {
			continue
		}
		if best == "" || (r.LatencyMS > 0 && r.LatencyMS < bestMS) {
			best, bestMS = node.ID, r.LatencyMS
		}
	}
	return best
}
