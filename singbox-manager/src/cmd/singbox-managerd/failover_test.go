package main

import (
	"testing"

	managerconfig "github.com/openwrt-singbox/singbox-manager/internal/config"
	"github.com/openwrt-singbox/singbox-manager/internal/health"
)

func TestPickFastestSkipsDeadNodes(t *testing.T) {
	nodes := []managerconfig.Node{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}}
	results := map[string]health.EndpointResult{
		"a": {Health: "down"},
		"b": {Health: "ok", LatencyMS: 640},
		"c": {Health: "ok", LatencyMS: 330},
		"d": {Health: "error"},
	}
	if got := pickFastest(nodes, results); got != "c" {
		t.Fatalf("pickFastest = %q, want c", got)
	}
	if got := pickFastest(nodes, map[string]health.EndpointResult{"a": {Health: "down"}}); got != "" {
		t.Fatalf("pickFastest with no working node = %q, want empty", got)
	}
}

func TestFailoverCandidatesExcludeSelectedDisabledAndForeign(t *testing.T) {
	cfg := managerconfig.Config{Nodes: map[string]managerconfig.Node{
		"sel":     {ID: "sel", Enabled: true, Subscription: "s1"},
		"ok":      {ID: "ok", Enabled: true, Subscription: "s1"},
		"off":     {ID: "off", Enabled: false, Subscription: "s1"},
		"foreign": {ID: "foreign", Enabled: true, Subscription: "s2"},
		"manual":  {ID: "manual", Enabled: true},
	}}
	group := managerconfig.Group{ID: "g", SelectedNode: "sel", Subscriptions: []string{"s1"}}
	got := failoverCandidates(cfg, group)
	if len(got) != 2 || got[0].ID != "manual" || got[1].ID != "ok" {
		t.Fatalf("candidates = %+v, want [manual ok]", got)
	}
}

func TestFailoverAppliesOnlyToPinnedStrategies(t *testing.T) {
	for strategy, want := range map[string]bool{"manual": true, "selector": true, "": true, "urltest": false, "load-balance": false} {
		cfg := managerconfig.Config{
			Manager: managerconfig.Manager{Enabled: true, ActiveGroup: "g"},
			Groups:  map[string]managerconfig.Group{"g": {ID: "g", Enabled: true, Strategy: strategy}},
		}
		if got := failoverApplies(cfg); got != want {
			t.Errorf("strategy %q: failoverApplies = %v, want %v", strategy, got, want)
		}
	}
}
