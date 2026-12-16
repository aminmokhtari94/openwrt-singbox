package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	managerconfig "github.com/openwrt-singbox/singbox-manager/internal/config"
	"github.com/openwrt-singbox/singbox-manager/internal/firewall"
	"github.com/openwrt-singbox/singbox-manager/internal/health"
	"github.com/openwrt-singbox/singbox-manager/internal/render"
	"github.com/openwrt-singbox/singbox-manager/internal/ruleset"
	"github.com/openwrt-singbox/singbox-manager/internal/runtime"
	"github.com/openwrt-singbox/singbox-manager/internal/subscription"
)

const (
	defaultConfigPath = "/etc/config/singbox-manager"
	defaultSocketPath = managerconfig.DefaultSocketPath
)

type ManagerConfig struct {
	Enabled       bool   `json:"enabled"`
	Paused        bool   `json:"paused"`
	ActiveGroup   string `json:"active_group"`
	RuntimeMode   string `json:"runtime_mode"`
	SelectedNode  string `json:"selected_node"`
	Strategy      string `json:"strategy"`
	Health        string `json:"health"`
	LatencyMS     int    `json:"latency_ms"`
	SocketPath    string `json:"socket_path"`
	SingBoxBinary string `json:"sing_box_bin"`
	TProxyEnabled bool   `json:"tproxy_enabled"`
	DNSHijack     bool   `json:"dns_hijack"`
	KillSwitch    bool   `json:"kill_switch"`
	TUNEnabled    bool   `json:"tun_enabled"`
}

type Status struct {
	Daemon             bool   `json:"daemon"`
	ManagerEnabled     bool   `json:"manager_enabled"`
	ManagerPaused      bool   `json:"manager_paused"`
	Running            bool   `json:"running"`
	SingBoxPID         int    `json:"sing_box_pid"`
	ActiveGroup        string `json:"active_group"`
	SelectedProfile    string `json:"selected_profile"`
	SelectedOutbound   string `json:"selected_outbound"`
	RuntimeMode        string `json:"runtime_mode"`
	Strategy           string `json:"strategy"`
	Health             string `json:"health"`
	ActiveSubscription string `json:"active_subscription"`
	LatencyMS          int    `json:"latency_ms"`
	MemoryKB           uint64 `json:"memory_kb"`
	CPUPercent         string `json:"cpu_percent"`
	Connections        int    `json:"connections"`
	RxBytes            uint64 `json:"rx_bytes"`
	TxBytes            uint64 `json:"tx_bytes"`
	TProxyEnabled      bool   `json:"tproxy_enabled"`
	DNSHijack          bool   `json:"dns_hijack"`
	KillSwitch         bool   `json:"kill_switch"`
	NftablesInclude    string `json:"nftables_include"`
	TUNEnabled         bool   `json:"tun_enabled"`
	// StaleDataPath is set when sing-box is not running but its firewall/policy
	// routing is still installed, which leaves in-scope devices without internet.
	StaleDataPath bool `json:"stale_datapath"`
}

type RPCRequest struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type RPCError struct {
	Error string `json:"error"`
}

type IDParams struct {
	ID string `json:"id"`
}

type EnabledParams struct {
	Enabled bool `json:"enabled"`
}

type LatencyParams struct {
	URL string `json:"url"`
}

type NodeTestParams struct {
	ID  string `json:"id"`
	URL string `json:"url,omitempty"`
}

type DNSTestParams struct {
	Server string `json:"server"`
	Domain string `json:"domain"`
}

type ImportPayload struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Input          string `json:"input"`
	Format         string `json:"format"`
	UpdateInterval string `json:"update_interval"`
}

type SubscriptionPayload struct {
	ID             string `json:"id"`
	Enabled        *bool  `json:"enabled,omitempty"`
	Name           string `json:"name"`
	URL            string `json:"url"`
	Format         string `json:"format"`
	UpdateInterval string `json:"update_interval"`
	Group          string `json:"group"`
}

type NodePayload struct {
	ID               string `json:"id"`
	Enabled          *bool  `json:"enabled,omitempty"`
	Name             string `json:"name"`
	Type             string `json:"type"`
	Address          string `json:"address"`
	Server           string `json:"server"`
	Port             int    `json:"port"`
	UUID             string `json:"uuid"`
	Password         string `json:"password"`
	Method           string `json:"method"`
	Security         string `json:"security"`
	TLS              bool   `json:"tls"`
	Flow             string `json:"flow"`
	Transport        string `json:"transport"`
	Host             string `json:"host"`
	Path             string `json:"path"`
	SNI              string `json:"sni"`
	ALPN             string `json:"alpn"`
	Insecure         bool   `json:"insecure"`
	RealityPublicKey string `json:"reality_public_key"`
	RealityShortID   string `json:"reality_short_id"`
	Fingerprint      string `json:"fingerprint"`
	Congestion       string `json:"congestion"`
	UDPRelayMode     string `json:"udp_relay_mode"`
	Tag              string `json:"tag"`
	Subscription     string `json:"subscription"`
}

type GroupPayload struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Strategy      string   `json:"strategy"`
	RouteFinal    string   `json:"route_final"`
	DNSFinal      string   `json:"dns_final"`
	SelectedNode  string   `json:"selected_node"`
	Subscriptions []string `json:"subscriptions"`
}

type DNSServerPayload struct {
	ID      string `json:"id"`
	Enabled *bool  `json:"enabled,omitempty"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Address string `json:"address"`
	Detour  string `json:"detour"`
}

type DNSRulePayload struct {
	ID       string   `json:"id"`
	Enabled  *bool    `json:"enabled,omitempty"`
	Name     string   `json:"name"`
	Group    string   `json:"group"`
	Sources  []string `json:"sources"`
	RuleSets []string `json:"rulesets"`
	Server   string   `json:"server"`
}

type RuleSetPayload struct {
	ID             string `json:"id"`
	Enabled        *bool  `json:"enabled,omitempty"`
	Name           string `json:"name"`
	Type           string `json:"type"`
	Format         string `json:"format"`
	URL            string `json:"url"`
	Path           string `json:"path"`
	UpdateInterval string `json:"update_interval"`
}

type RouteRulePayload struct {
	ID       string   `json:"id"`
	Enabled  *bool    `json:"enabled,omitempty"`
	Name     string   `json:"name"`
	Group    string   `json:"group"`
	Sources  []string `json:"sources"`
	RuleSets []string `json:"rulesets"`
	Outbound string   `json:"outbound"`
}

type TransparentPayload struct {
	DefaultMode  string          `json:"default_mode"`
	LANIfnames   []string        `json:"lan_ifnames"`
	BypassSubnet []string        `json:"bypass_subnet"`
	Devices      []DevicePayload `json:"devices"`
	DNSHijack    bool            `json:"dns_hijack"`
	KillSwitch   bool            `json:"kill_switch"`
}

type DevicePayload struct {
	ID        string `json:"id"`
	Enabled   bool   `json:"enabled"`
	Name      string `json:"name"`
	MAC       string `json:"mac"`
	IPv4      string `json:"ipv4"`
	IPv6      string `json:"ipv6"`
	Mode      string `json:"mode"`
	BypassUDP bool   `json:"bypass_udp"`
	Group     string `json:"group"`
}

type TUNPayload struct {
	Enabled      bool   `json:"enabled"`
	AutoRoute    bool   `json:"auto_route"`
	AutoRedirect bool   `json:"auto_redirect"`
	Inet4Address string `json:"inet4_address"`
	Inet6Address string `json:"inet6_address"`
}

type LogsParams struct {
	Lines int `json:"lines"`
}

type RuntimeStats struct {
	Connections int    `json:"connections"`
	RxBytes     uint64 `json:"rx_bytes"`
	TxBytes     uint64 `json:"tx_bytes"`
}

type Device struct {
	IP     string `json:"ip"`
	MAC    string `json:"mac"`
	Name   string `json:"name"`
	Source string `json:"source"`
}

func main() {
	if filepath.Base(os.Args[0]) == "singbox.manager" {
		runRPCD(os.Args[1:])
		return
	}

	if len(os.Args) < 2 {
		runServe(os.Args[1:])
		return
	}

	switch os.Args[1] {
	case "serve":
		runServe(os.Args[2:])
	case "cleanup":
		runCleanup(os.Args[2:])
	case "rpcd":
		runRPCD(os.Args[2:])
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", os.Args[1])
		os.Exit(2)
	}
}

func runServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	configPath := fs.String("config", defaultConfigPath, "UCI config path")
	socketPath := fs.String("socket", "", "Unix socket path")
	_ = fs.Parse(args)

	cfg, err := loadConfig(*configPath)
	if err != nil {
		log.Printf("failed to load config: %v", err)
		cfg = defaultConfig()
	}
	if *socketPath != "" {
		cfg.SocketPath = *socketPath
	}

	if err := os.MkdirAll(filepath.Dir(cfg.SocketPath), 0755); err != nil {
		log.Fatalf("failed to create socket directory: %v", err)
	}
	_ = os.Remove(cfg.SocketPath)

	listener, err := net.Listen("unix", cfg.SocketPath)
	if err != nil {
		log.Fatalf("failed to listen on %s: %v", cfg.SocketPath, err)
	}
	defer listener.Close()
	if err := os.Chmod(cfg.SocketPath, 0660); err != nil {
		log.Printf("failed to chmod socket: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/rpc", func(w http.ResponseWriter, r *http.Request) {
		handleRPC(w, r, *configPath)
	})

	startHealthScheduler(*configPath)
	startSubscriptionScheduler(*configPath)
	startRuleSetScheduler(*configPath)
	startRuntimeSupervisor(*configPath)
	startFailoverWatchdog(*configPath)
	startSignalCleanup(*configPath)

	log.Printf("singbox-managerd listening on %s", cfg.SocketPath)
	if err := http.Serve(listener, mux); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("server stopped: %v", err)
	}
}

func runCleanup(args []string) {
	fs := flag.NewFlagSet("cleanup", flag.ExitOnError)
	configPath := fs.String("config", defaultConfigPath, "UCI config path")
	_ = fs.Parse(args)

	if err := cleanupRuntime(*configPath); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func startSignalCleanup(configPath string) {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-signals
		if err := cleanupRuntime(configPath); err != nil {
			log.Printf("runtime cleanup after %s failed: %v", sig, err)
		}
		os.Exit(0)
	}()
}

// cleanupResult tears down sing-box and every piece of transparent-proxy
// plumbing (nft include, policy routing) without touching the saved config.
func cleanupResult(configPath string) map[string]any {
	if err := cleanupRuntime(configPath); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "message": "proxy rules removed"}
}

func cleanupRuntime(configPath string) error {
	cfg, err := managerconfig.Load(configPath)
	if err != nil {
		defaultCfg := managerconfig.DefaultConfig()
		cfg = &defaultCfg
	}
	_, err = runtime.Control(*cfg, runtime.ActionTeardown, runtime.DefaultPaths, render.Render)
	return err
}

func startRuntimeSupervisor(configPath string) {
	cfg, err := managerconfig.Load(configPath)
	if err != nil {
		log.Printf("runtime supervision skipped: %v", err)
		return
	}
	if managedRuntimePID(runtime.DefaultPaths) > 0 {
		runtime.Supervise(*cfg, runtime.DefaultPaths, render.Render)
		log.Printf("runtime supervision attached to existing sing-box process")
		return
	}
	if !cfg.Manager.Active() {
		// Management-only: keep serving the UI/RPC but never bring the proxy or
		// its firewall rules up on our own. Honours singbox-manager.main.paused
		// so a reboot does not silently divert the admin's LAN.
		log.Printf("runtime supervision idle (enabled=%v paused=%v); serving management RPC only", cfg.Manager.Enabled, cfg.Manager.Paused)
		return
	}
	// Cold start: after a reboot the pid file lives on tmpfs and nothing is
	// running, so the manager has to bring sing-box up itself. The supervisor
	// retries on a timer, which also covers the boot window where the network
	// or fw4 is not ready yet.
	runtime.Supervise(*cfg, runtime.DefaultPaths, render.Render)
	log.Printf("manager enabled with no running sing-box; starting runtime")
}

func startSubscriptionScheduler(configPath string) {
	go func() {
		delay := 15 * time.Second
		for {
			time.Sleep(delay)
			delay = time.Minute
			cfg, err := managerconfig.Load(configPath)
			if err != nil {
				log.Printf("scheduled subscription update skipped: %v", err)
				continue
			}
			if !cfg.Manager.Active() {
				continue
			}
			now := time.Now().UTC()
			for _, source := range cfg.Subscriptions {
				if !subscription.Due(source, now) {
					continue
				}
				imported, err := refreshSubscriptionByID(configPath, source.ID)
				if err != nil {
					log.Printf("scheduled subscription %s update failed: %v", source.ID, err)
					continue
				}
				log.Printf("scheduled subscription %s updated: %d nodes", source.ID, imported)
			}
		}
	}()
}

func startHealthScheduler(configPath string) {
	go func() {
		delay := 5 * time.Second
		for {
			time.Sleep(delay)
			cfg, err := managerconfig.Load(configPath)
			if err != nil {
				log.Printf("scheduled health check skipped: %v", err)
				delay = time.Hour
				continue
			}
			delay = healthInterval(*cfg)
			if !cfg.Manager.Active() {
				continue
			}
			result := health.CheckURL(context.Background(), *cfg, probeOptions(*cfg, ""))
			nodes, groups, subscriptions := health.ToHealthStates(result)
			if err := managerconfig.UpdateHealth(configPath, nodes, groups, subscriptions); err != nil {
				log.Printf("scheduled health check failed: %v", err)
			}
		}
	}()
}

func healthInterval(cfg managerconfig.Config) time.Duration {
	interval, err := time.ParseDuration(cfg.Manager.UpdateInterval)
	if err != nil || interval <= 0 {
		return 24 * time.Hour
	}
	if interval < time.Minute {
		return time.Minute
	}
	return interval
}

func startRuleSetScheduler(configPath string) {
	go func() {
		delay := 10 * time.Second
		for {
			time.Sleep(delay)
			delay = time.Hour
			cfg, err := managerconfig.Load(configPath)
			if err != nil {
				log.Printf("scheduled ruleset update skipped: %v", err)
				continue
			}
			if !cfg.Manager.Active() {
				continue
			}
			proxyAddr := localProxyAddr(*cfg)
			for _, entry := range cfg.RuleSets {
				if !ruleset.Due(entry, time.Now().UTC()) {
					continue
				}
				result, err := ruleset.Download(context.Background(), entry, proxyAddr)
				if err != nil {
					_ = managerconfig.MarkRuleSetError(configPath, entry.ID, err.Error())
					log.Printf("scheduled ruleset %s update failed: %v", entry.ID, err)
					continue
				}
				_ = managerconfig.MarkRuleSetUpdated(configPath, entry.ID)
				log.Printf("scheduled ruleset %s updated: %d bytes at %s", entry.ID, result.Bytes, result.Path)
			}
		}
	}()
}

func runRPCD(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: singbox-managerd rpcd <list|call>")
		os.Exit(2)
	}

	switch args[0] {
	case "list":
		writeJSON(map[string]map[string]any{
			"status":                {},
			"start":                 {},
			"stop":                  {},
			"cleanup":               {},
			"restart":               {},
			"reload":                {},
			"validate":              {},
			"manager_set_enabled":   {"enabled": "boolean"},
			"manager_set_paused":    {"paused": "boolean"},
			"manager_set_mode":      {"mode": "string"},
			"group_set":             {"group": "object"},
			"subscriptions":         {},
			"subscription_set":      {"subscription": "object"},
			"subscription_delete":   {"id": "string"},
			"subscription_import":   {"request": "object"},
			"refresh_subscription":  {"id": "string"},
			"refresh_subscriptions": {},
			"nodes":                 {},
			"node_set":              {"node": "object"},
			"node_delete":           {"id": "string"},
			"node_select":           {"id": "string"},
			"node_ping_test":        {"id": "string"},
			"node_latency_test":     {"id": "string", "url": "string"},
			"nodes_url_test":        {"url": "string"},
			"health_check":          {},
			"latency_test":          {"url": "string"},
			"dns":                   {},
			"dns_server_set":        {"server": "object"},
			"dns_server_delete":     {"id": "string"},
			"dns_rule_set":          {"rule": "object"},
			"dns_rule_delete":       {"id": "string"},
			"dns_test":              {"server": "string", "domain": "string"},
			"routing":               {},
			"route_rule_set":        {"rule": "object"},
			"route_rule_delete":     {"id": "string"},
			"ruleset_set":           {"ruleset": "object"},
			"ruleset_delete":        {"id": "string"},
			"refresh_ruleset":       {"id": "string"},
			"runtime_stats":         {},
			"logs":                  {"lines": "number"},
			"devices":               {},
			"transparent":           {},
			"transparent_set":       {"transparent": "object"},
			"tun":                   {},
			"tun_set":               {"tun": "object"},
		})
	case "call":
		if len(args) < 2 {
			writeJSON(RPCError{Error: "missing method"})
			os.Exit(1)
		}
		callDaemon(args[1], os.Stdin)
	default:
		writeJSON(RPCError{Error: "unsupported rpcd command"})
		os.Exit(1)
	}
}

// clientTimeout bounds how long the CLI/rpcd wrapper waits for the daemon. Most
// RPCs are near-instant, but the real node tests stand up a throwaway sing-box
// and run per-node delay probes, which take well over the default few seconds.
func clientTimeout(method string) time.Duration {
	switch method {
	case "nodes_url_test", "health_check":
		return 120 * time.Second
	case "node_latency_test", "node_ping_test", "latency_test", "dns_test":
		return 30 * time.Second
	case "stop", "cleanup":
		// Teardown waits up to 5s for sing-box to exit, then reloads fw4.
		return 30 * time.Second
	default:
		return 5 * time.Second
	}
}

func callDaemon(method string, input io.Reader) {
	cfg, err := loadConfig(defaultConfigPath)
	if err != nil {
		cfg = defaultConfig()
	}

	var params json.RawMessage
	body, _ := io.ReadAll(input)
	if len(strings.TrimSpace(string(body))) > 0 {
		params = body
	}

	reqBody, _ := json.Marshal(RPCRequest{Method: method, Params: params})
	client := http.Client{
		Timeout: clientTimeout(method),
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				dialer := net.Dialer{}
				return dialer.DialContext(ctx, "unix", cfg.SocketPath)
			},
		},
	}

	resp, err := client.Post("http://unix/rpc", "application/json", strings.NewReader(string(reqBody)))
	if err != nil {
		if method == "status" {
			writeJSON(statusUnavailable(cfg, err))
			return
		}
		// With the daemon down nothing else can remove a leftover data path, so
		// tear it down from this (root) rpcd process directly.
		if method == "cleanup" {
			writeJSON(cleanupResult(defaultConfigPath))
			return
		}
		writeJSON(RPCError{Error: err.Error()})
		os.Exit(1)
	}
	defer resp.Body.Close()

	if _, err := io.Copy(os.Stdout, resp.Body); err != nil {
		writeJSON(RPCError{Error: err.Error()})
		os.Exit(1)
	}
}

func handleRPC(w http.ResponseWriter, r *http.Request, configPath string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req RPCRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeHTTPJSON(w, http.StatusBadRequest, RPCError{Error: err.Error()})
		return
	}

	switch req.Method {
	case "status":
		cfg, err := loadConfig(configPath)
		if err != nil {
			cfg = defaultConfig()
		}
		writeHTTPJSON(w, http.StatusOK, collectStatus(cfg))
	case "validate":
		writeHTTPJSON(w, http.StatusOK, validateRuntimeConfig(configPath))
	case "manager_set_enabled":
		writeHTTPJSON(w, http.StatusOK, setManagerEnabled(configPath, req.Params))
	case "manager_set_mode":
		writeHTTPJSON(w, http.StatusOK, applyMutation(configPath, setManagerMode(configPath, req.Params)))
	case "group_set":
		writeHTTPJSON(w, http.StatusOK, applyMutation(configPath, setGroup(configPath, req.Params)))
	case "subscriptions":
		writeHTTPJSON(w, http.StatusOK, listSubscriptions(configPath))
	case "subscription_set":
		writeHTTPJSON(w, http.StatusOK, applyMutation(configPath, setSubscription(configPath, req.Params)))
	case "subscription_delete":
		writeHTTPJSON(w, http.StatusOK, applyMutation(configPath, deleteSubscription(configPath, req.Params)))
	case "subscription_import":
		writeHTTPJSON(w, http.StatusOK, applyMutation(configPath, importSubscription(configPath, req.Params)))
	case "refresh_subscription":
		writeHTTPJSON(w, http.StatusOK, applyMutation(configPath, refreshSubscription(configPath, req.Params)))
	case "refresh_subscriptions":
		writeHTTPJSON(w, http.StatusOK, applyMutation(configPath, refreshSubscriptions(configPath)))
	case "nodes":
		writeHTTPJSON(w, http.StatusOK, listNodes(configPath))
	case "node_set":
		writeHTTPJSON(w, http.StatusOK, applyMutation(configPath, setNode(configPath, req.Params)))
	case "node_delete":
		writeHTTPJSON(w, http.StatusOK, applyMutation(configPath, deleteNode(configPath, req.Params)))
	case "node_select":
		writeHTTPJSON(w, http.StatusOK, applyMutation(configPath, selectNode(configPath, req.Params)))
	case "node_ping_test":
		writeHTTPJSON(w, http.StatusOK, nodePingTest(configPath, req.Params))
	case "node_latency_test":
		writeHTTPJSON(w, http.StatusOK, nodeLatencyTest(configPath, req.Params))
	case "health_check":
		writeHTTPJSON(w, http.StatusOK, healthCheck(configPath))
	case "nodes_url_test":
		writeHTTPJSON(w, http.StatusOK, nodesURLTest(configPath, req.Params))
	case "latency_test":
		writeHTTPJSON(w, http.StatusOK, latencyTest(req.Params))
	case "dns":
		writeHTTPJSON(w, http.StatusOK, listDNS(configPath))
	case "dns_server_set":
		writeHTTPJSON(w, http.StatusOK, applyMutation(configPath, setDNSServer(configPath, req.Params)))
	case "dns_server_delete":
		writeHTTPJSON(w, http.StatusOK, applyMutation(configPath, deleteDNSServer(configPath, req.Params)))
	case "dns_rule_set":
		writeHTTPJSON(w, http.StatusOK, applyMutation(configPath, setDNSRule(configPath, req.Params)))
	case "dns_rule_delete":
		writeHTTPJSON(w, http.StatusOK, applyMutation(configPath, deleteDNSRule(configPath, req.Params)))
	case "dns_test":
		writeHTTPJSON(w, http.StatusOK, dnsTest(configPath, req.Params))
	case "routing":
		writeHTTPJSON(w, http.StatusOK, listRouting(configPath))
	case "route_rule_set":
		writeHTTPJSON(w, http.StatusOK, applyMutation(configPath, setRouteRule(configPath, req.Params)))
	case "route_rule_delete":
		writeHTTPJSON(w, http.StatusOK, applyMutation(configPath, deleteRouteRule(configPath, req.Params)))
	case "ruleset_set":
		writeHTTPJSON(w, http.StatusOK, applyMutation(configPath, setRuleSet(configPath, req.Params)))
	case "ruleset_delete":
		writeHTTPJSON(w, http.StatusOK, applyMutation(configPath, deleteRuleSet(configPath, req.Params)))
	case "refresh_ruleset":
		writeHTTPJSON(w, http.StatusOK, applyMutation(configPath, refreshRuleSet(configPath, req.Params)))
	case "runtime_stats":
		writeHTTPJSON(w, http.StatusOK, runtimeStats())
	case "logs":
		writeHTTPJSON(w, http.StatusOK, logs(req.Params))
	case "devices":
		writeHTTPJSON(w, http.StatusOK, devices())
	case "transparent":
		writeHTTPJSON(w, http.StatusOK, transparentStatus(configPath))
	case "transparent_set":
		writeHTTPJSON(w, http.StatusOK, applyMutation(configPath, setTransparent(configPath, req.Params)))
	case "tun":
		writeHTTPJSON(w, http.StatusOK, tunStatus(configPath))
	case "tun_set":
		writeHTTPJSON(w, http.StatusOK, applyMutation(configPath, setTUN(configPath, req.Params)))
	case "start":
		writeHTTPJSON(w, http.StatusOK, startRuntime(configPath))
	case "stop":
		writeHTTPJSON(w, http.StatusOK, stopRuntime(configPath))
	case "cleanup":
		writeHTTPJSON(w, http.StatusOK, cleanupResult(configPath))
	case "restart":
		writeHTTPJSON(w, http.StatusOK, restartRuntime(configPath))
	case "reload":
		writeHTTPJSON(w, http.StatusOK, controlRuntime(configPath, runtime.ActionReload))
	case "manager_set_paused":
		writeHTTPJSON(w, http.StatusOK, setManagerPaused(configPath, req.Params))
	default:
		writeHTTPJSON(w, http.StatusNotFound, RPCError{Error: "unknown method"})
	}
}

func listSubscriptions(configPath string) map[string]any {
	cfg, err := managerconfig.Load(configPath)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	subscriptions := make([]managerconfig.Subscription, 0, len(cfg.Subscriptions))
	for _, source := range cfg.Subscriptions {
		subscriptions = append(subscriptions, source)
	}
	sort.Slice(subscriptions, func(i, j int) bool {
		return subscriptions[i].ID < subscriptions[j].ID
	})
	return map[string]any{"ok": true, "subscriptions": subscriptions}
}

func setManagerEnabled(configPath string, raw json.RawMessage) map[string]any {
	var params EnabledParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &params); err != nil {
			return validationResult(false, runtime.Result{}, err)
		}
	}
	if err := managerconfig.SetManagerEnabled(configPath, params.Enabled); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "enabled": params.Enabled}
}

func setManagerMode(configPath string, raw json.RawMessage) map[string]any {
	var params struct {
		Mode string `json:"mode"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &params); err != nil {
			return validationResult(false, runtime.Result{}, err)
		}
	}
	if err := managerconfig.SetManagerRuntimeMode(configPath, params.Mode); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "mode": params.Mode}
}

func setGroup(configPath string, raw json.RawMessage) map[string]any {
	group, err := decodeGroup(raw)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	if err := managerconfig.SetGroupSettings(configPath, group); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "group": group.ID}
}

func setSubscription(configPath string, raw json.RawMessage) map[string]any {
	subscription, groupID, err := decodeSubscription(raw)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	if err := managerconfig.UpsertSubscription(configPath, subscription, groupID); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "subscription": subscription.ID}
}

func deleteSubscription(configPath string, raw json.RawMessage) map[string]any {
	params, err := decodeIDParams(raw)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	if err := managerconfig.DeleteSubscription(configPath, params.ID); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "subscription": params.ID}
}

func importSubscription(configPath string, raw json.RawMessage) map[string]any {
	payload, err := decodeImportPayload(raw)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	input := strings.TrimSpace(payload.Input)
	if input == "" {
		return validationResult(false, runtime.Result{}, fmt.Errorf("subscription or config link is required"))
	}
	if payload.Format == "" {
		payload.Format = "auto"
	}
	if payload.UpdateInterval == "" {
		payload.UpdateInterval = "24h"
	}

	cfg, err := managerconfig.Load(configPath)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	id := payload.ID
	if id == "" {
		id = generatedImportID(input)
	}
	name := firstNonEmpty(payload.Name, id)

	if isRemoteSubscriptionInput(input) {
		entry := managerconfig.Subscription{
			ID:             id,
			Enabled:        true,
			Name:           name,
			URL:            input,
			Format:         payload.Format,
			UpdateInterval: payload.UpdateInterval,
			Health:         "unknown",
		}
		if err := managerconfig.UpsertSubscription(configPath, entry, cfg.Manager.ActiveGroup); err != nil {
			return validationResult(false, runtime.Result{}, err)
		}
		result := refreshSubscription(configPath, mustMarshal(IDParams{ID: id}))
		result["subscription"] = id
		result["saved"] = true
		result["remote"] = true
		return result
	}

	nodes, err := subscription.Parse([]byte(input), payload.Format)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	entry := managerconfig.Subscription{
		ID:             id,
		Enabled:        false,
		Name:           name,
		Format:         "plain",
		UpdateInterval: payload.UpdateInterval,
		Health:         "ok",
	}
	if err := managerconfig.UpsertSubscription(configPath, entry, cfg.Manager.ActiveGroup); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	nodes = subscription.AssignSource(nodes, id)
	if err := managerconfig.ReplaceSubscriptionNodes(configPath, id, nodes); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "subscription": id, "saved": true, "remote": false, "imported": len(nodes)}
}

func refreshSubscription(configPath string, raw json.RawMessage) map[string]any {
	params, err := decodeIDParams(raw)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	imported, err := refreshSubscriptionByID(configPath, params.ID)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "subscription": params.ID, "imported": imported}
}

func refreshSubscriptions(configPath string) map[string]any {
	cfg, err := managerconfig.Load(configPath)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	refreshed := 0
	imported := 0
	failures := []map[string]string{}
	for _, source := range cfg.Subscriptions {
		if !source.Enabled {
			continue
		}
		count, err := refreshSubscriptionByID(configPath, source.ID)
		if err != nil {
			failures = append(failures, map[string]string{"id": source.ID, "error": err.Error()})
			continue
		}
		refreshed++
		imported += count
	}
	return map[string]any{
		"ok":        len(failures) == 0,
		"refreshed": refreshed,
		"imported":  imported,
		"failures":  failures,
	}
}

func refreshSubscriptionByID(configPath string, id string) (int, error) {
	cfg, err := managerconfig.Load(configPath)
	if err != nil {
		return 0, err
	}
	source, ok := cfg.Subscriptions[id]
	if !ok {
		return 0, fmt.Errorf("subscription %q not found", id)
	}
	if !source.Enabled {
		return 0, fmt.Errorf("subscription %q is disabled", id)
	}

	data, err := subscription.Fetch(context.Background(), source.URL)
	if err != nil {
		_ = managerconfig.MarkSubscriptionError(configPath, id, err.Error())
		return 0, err
	}
	nodes, err := subscription.Parse(data, source.Format)
	if err != nil {
		_ = managerconfig.MarkSubscriptionError(configPath, id, err.Error())
		return 0, err
	}
	nodes = subscription.AssignSource(nodes, id)
	if err := managerconfig.ReplaceSubscriptionNodes(configPath, id, nodes); err != nil {
		return 0, err
	}
	return len(nodes), nil
}

func listNodes(configPath string) map[string]any {
	cfg, err := managerconfig.Load(configPath)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	nodes := make([]managerconfig.Node, 0, len(cfg.Nodes))
	for _, node := range cfg.Nodes {
		nodes = append(nodes, node)
	}
	sort.Slice(nodes, func(i, j int) bool {
		return nodes[i].ID < nodes[j].ID
	})
	subscriptions := make([]managerconfig.Subscription, 0, len(cfg.Subscriptions))
	for _, source := range cfg.Subscriptions {
		subscriptions = append(subscriptions, source)
	}
	sort.Slice(subscriptions, func(i, j int) bool {
		return subscriptions[i].ID < subscriptions[j].ID
	})
	selected := ""
	strategy := ""
	group := cfg.ActiveGroup()
	if group != nil {
		selected = group.SelectedNode
		strategy = group.Strategy
	}
	return map[string]any{
		"ok":            true,
		"active_group":  cfg.Manager.ActiveGroup,
		"group":         cfg.ActiveGroup(),
		"selected_node": selected,
		"strategy":      strategy,
		"nodes":         nodes,
		"subscriptions": subscriptions,
	}
}

func listDNS(configPath string) map[string]any {
	cfg, err := managerconfig.Load(configPath)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	servers := make([]managerconfig.DNSServer, 0, len(cfg.DNSServers))
	for _, server := range cfg.DNSServers {
		servers = append(servers, server)
	}
	sort.Slice(servers, func(i, j int) bool {
		return servers[i].ID < servers[j].ID
	})
	rules := make([]managerconfig.DNSRule, 0, len(cfg.DNSRules))
	for _, rule := range cfg.DNSRules {
		rules = append(rules, rule)
	}
	sort.Slice(rules, func(i, j int) bool {
		return rules[i].ID < rules[j].ID
	})
	dnsFinal := ""
	if group := cfg.ActiveGroup(); group != nil {
		dnsFinal = group.DNSFinal
	}
	dnsServers, dnsRules, dnsInbound := renderedDNSDebug(*cfg)
	return map[string]any{
		"ok":                 true,
		"active_group":       cfg.Manager.ActiveGroup,
		"group":              cfg.ActiveGroup(),
		"dns_final":          dnsFinal,
		"servers":            servers,
		"rules":              rules,
		"capture_enabled":    cfg.Transparent.Active() && cfg.Transparent.DNSHijack,
		"warnings":           dnsWarnings(*cfg),
		"rendered_servers":   dnsServers,
		"rendered_rules":     dnsRules,
		"active_dns_inbound": dnsInbound,
		"devices":            discoverDevices(),
	}
}

func dnsWarnings(cfg managerconfig.Config) []string {
	warnings := []string{}
	if cfg.Transparent.Active() && cfg.Transparent.DNSHijack && !hasUsableDNSUpstream(cfg) {
		warnings = append(warnings, "DNS capture is enabled but no DNS server is enabled with a usable address")
	}
	return warnings
}

func hasUsableDNSUpstream(cfg managerconfig.Config) bool {
	for _, server := range cfg.DNSServers {
		if server.Enabled && server.Address != "" {
			return true
		}
	}
	return false
}

func renderedDNSDebug(cfg managerconfig.Config) ([]map[string]any, []map[string]any, map[string]any) {
	data, err := render.Render(cfg)
	if err != nil {
		return nil, nil, nil
	}
	var document struct {
		DNS *struct {
			Servers []map[string]any `json:"servers"`
			Rules   []map[string]any `json:"rules"`
		} `json:"dns"`
		Inbounds []map[string]any `json:"inbounds"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		return nil, nil, nil
	}
	// Router-bound DNS is nat-redirected into the dns-in inbound; off-router DNS
	// is tproxied into tproxy-in. sing-box's hijack-dns route rule answers both.
	// Report dns-in (falling back to tproxy-in) so the UI shows where capture
	// happens.
	var inbound map[string]any
	for _, candidate := range document.Inbounds {
		if candidate["tag"] == "dns-in" {
			inbound = candidate
			break
		}
		if candidate["tag"] == "tproxy-in" && inbound == nil {
			inbound = candidate
		}
	}
	if document.DNS == nil {
		return nil, nil, inbound
	}
	return document.DNS.Servers, document.DNS.Rules, inbound
}

func setDNSRule(configPath string, raw json.RawMessage) map[string]any {
	rule, err := decodeDNSRule(raw)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	if err := managerconfig.UpsertDNSRule(configPath, rule); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "rule": rule.ID}
}

func deleteDNSRule(configPath string, raw json.RawMessage) map[string]any {
	params, err := decodeIDParams(raw)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	if err := managerconfig.DeleteDNSRule(configPath, params.ID); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "rule": params.ID}
}

func setDNSServer(configPath string, raw json.RawMessage) map[string]any {
	server, err := decodeDNSServer(raw)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	if err := managerconfig.UpsertDNSServer(configPath, server); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "server": server.ID}
}

func deleteDNSServer(configPath string, raw json.RawMessage) map[string]any {
	params, err := decodeIDParams(raw)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	if err := managerconfig.DeleteDNSServer(configPath, params.ID); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "server": params.ID}
}

func listRouting(configPath string) map[string]any {
	cfg, err := managerconfig.LoadUnvalidated(configPath)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	validationErr := managerconfig.Validate(*cfg)
	groups := make([]managerconfig.Group, 0, len(cfg.Groups))
	for _, group := range cfg.Groups {
		groups = append(groups, group)
	}
	sort.Slice(groups, func(i, j int) bool {
		return groups[i].ID < groups[j].ID
	})
	sets := make([]managerconfig.RuleSet, 0, len(cfg.RuleSets))
	for _, set := range cfg.RuleSets {
		if set.Path == "" {
			set.Path = ruleset.Path(set)
		}
		sets = append(sets, set)
	}
	sort.Slice(sets, func(i, j int) bool {
		return sets[i].ID < sets[j].ID
	})
	routeRules := make([]managerconfig.RouteRule, 0, len(cfg.RouteRules))
	for _, rule := range cfg.RouteRules {
		routeRules = append(routeRules, rule)
	}
	sort.Slice(routeRules, func(i, j int) bool {
		return routeRules[i].ID < routeRules[j].ID
	})
	routeFinal := ""
	if group := cfg.ActiveGroup(); group != nil {
		routeFinal = group.RouteFinal
	}
	return map[string]any{
		"ok":           validationErr == nil,
		"errors":       managerconfig.ErrorStrings(validationErr),
		"active_group": cfg.Manager.ActiveGroup,
		"group":        cfg.ActiveGroup(),
		"runtime_mode": cfg.Manager.RuntimeMode,
		"route_final":  routeFinal,
		"groups":       groups,
		"rulesets":     sets,
		"route_rules":  routeRules,
		"devices":      discoverDevices(),
	}
}

func setRouteRule(configPath string, raw json.RawMessage) map[string]any {
	rule, err := decodeRouteRule(raw)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	if err := managerconfig.UpsertRouteRule(configPath, rule); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "rule": rule.ID}
}

func deleteRouteRule(configPath string, raw json.RawMessage) map[string]any {
	params, err := decodeIDParams(raw)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	if err := managerconfig.DeleteRouteRule(configPath, params.ID); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "rule": params.ID}
}

func setRuleSet(configPath string, raw json.RawMessage) map[string]any {
	entry, err := decodeRuleSet(raw)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	if err := managerconfig.UpsertRuleSet(configPath, entry); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "ruleset": entry.ID}
}

func deleteRuleSet(configPath string, raw json.RawMessage) map[string]any {
	params, err := decodeIDParams(raw)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	if err := managerconfig.DeleteRuleSet(configPath, params.ID); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "ruleset": params.ID}
}

func refreshRuleSet(configPath string, raw json.RawMessage) map[string]any {
	params, err := decodeIDParams(raw)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	cfg, err := managerconfig.Load(configPath)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	entry, ok := cfg.RuleSets[params.ID]
	if !ok {
		return validationResult(false, runtime.Result{}, fmt.Errorf("ruleset %q not found", params.ID))
	}
	result, err := ruleset.Download(context.Background(), entry, localProxyAddr(*cfg))
	if err != nil {
		_ = managerconfig.MarkRuleSetError(configPath, params.ID, err.Error())
		return validationResult(false, runtime.Result{}, err)
	}
	if err := managerconfig.MarkRuleSetUpdated(configPath, params.ID); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "id": result.ID, "path": result.Path, "bytes": result.Bytes}
}

func runtimeStats() map[string]any {
	stats := collectRuntimeStats()
	return map[string]any{
		"ok":          true,
		"connections": stats.Connections,
		"rx_bytes":    stats.RxBytes,
		"tx_bytes":    stats.TxBytes,
	}
}

func logs(raw json.RawMessage) map[string]any {
	params := LogsParams{Lines: 200}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &params)
	}
	if params.Lines <= 0 {
		params.Lines = 200
	}
	if params.Lines > 2000 {
		params.Lines = 2000
	}
	text := readManagerLogs(params.Lines)
	return map[string]any{"ok": true, "lines": params.Lines, "text": text}
}

func devices() map[string]any {
	return map[string]any{"ok": true, "devices": discoverDevices()}
}

func transparentStatus(configPath string) map[string]any {
	cfg, err := managerconfig.Load(configPath)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	preview := ""
	if cfg.Transparent.Active() {
		data, err := firewall.Render(*cfg)
		if err != nil {
			return validationResult(false, runtime.Result{}, err)
		}
		preview = string(data)
	}
	devices := make([]map[string]any, 0, len(cfg.Transparent.Devices))
	for _, device := range cfg.Transparent.Devices {
		devices = append(devices, map[string]any{
			"id":         device.ID,
			"enabled":    device.Enabled,
			"name":       device.Name,
			"mac":        device.MAC,
			"ipv4":       device.IPv4,
			"ipv6":       device.IPv6,
			"mode":       device.Mode,
			"bypass_udp": device.BypassUDP,
			"effective":  cfg.Transparent.Effective(device),
			"group":      device.Group,
		})
	}
	return map[string]any{
		"ok":               true,
		"default_mode":     cfg.Transparent.DefaultMode,
		"active":           cfg.Transparent.Active(),
		"uses_tproxy":      cfg.UsesTProxy(),
		"lan_ifnames":      cfg.Transparent.LANIfnames,
		"bypass_subnet":    cfg.Transparent.BypassSubnet,
		"devices":          devices,
		"dns_hijack":       cfg.Transparent.DNSHijack,
		"kill_switch":      cfg.Transparent.KillSwitch,
		"tproxy_port":      cfg.Manager.TProxyPort,
		"dns_port":         cfg.Manager.DNSPort,
		"nftables_include": runtime.DefaultPaths.NftablesInclude,
		"nftables_present": fileExists(runtime.DefaultPaths.NftablesInclude),
		"nftables_preview": preview,
		"lan_devices":      discoverDevices(),
	}
}

func tunStatus(configPath string) map[string]any {
	cfg, err := managerconfig.Load(configPath)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{
		"ok":            true,
		"enabled":       cfg.TUN.Enabled,
		"auto_route":    cfg.TUN.AutoRoute,
		"auto_redirect": cfg.TUN.AutoRedirect,
		"inet4_address": cfg.TUN.Inet4Address,
		"inet6_address": cfg.TUN.Inet6Address,
		"interface":     "singbox0",
	}
}

func setTransparent(configPath string, raw json.RawMessage) map[string]any {
	payload, err := decodeTransparent(raw)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	defaultMode := payload.DefaultMode
	if defaultMode == "" {
		defaultMode = "off"
	}
	transparent := managerconfig.Transparent{
		DefaultMode:  defaultMode,
		LANIfnames:   payload.LANIfnames,
		BypassSubnet: payload.BypassSubnet,
		DNSHijack:    payload.DNSHijack,
		KillSwitch:   payload.KillSwitch,
	}
	for _, device := range payload.Devices {
		mode := device.Mode
		if mode == "" {
			mode = "default"
		}
		// An empty ID lets the config layer derive the section name from Name.
		transparent.Devices = append(transparent.Devices, managerconfig.Device{
			ID:        device.ID,
			Enabled:   device.Enabled,
			Name:      device.Name,
			MAC:       device.MAC,
			IPv4:      device.IPv4,
			IPv6:      device.IPv6,
			Mode:      mode,
			BypassUDP: device.BypassUDP,
			Group:     device.Group,
		})
	}
	if err := managerconfig.UpsertTransparent(configPath, transparent); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "default_mode": transparent.DefaultMode, "active": transparent.Active()}
}

func setTUN(configPath string, raw json.RawMessage) map[string]any {
	payload, err := decodeTUN(raw)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	tun := managerconfig.TUN{
		Enabled:      payload.Enabled,
		AutoRoute:    payload.AutoRoute,
		AutoRedirect: payload.AutoRedirect,
		Inet4Address: payload.Inet4Address,
		Inet6Address: payload.Inet6Address,
	}
	if err := managerconfig.UpsertTUN(configPath, tun); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "enabled": tun.Enabled}
}

func setNode(configPath string, raw json.RawMessage) map[string]any {
	node, err := decodeNode(raw)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	if err := managerconfig.UpsertManualNode(configPath, node); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "node": node.ID}
}

func deleteNode(configPath string, raw json.RawMessage) map[string]any {
	params, err := decodeIDParams(raw)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	if err := managerconfig.DeleteManualNode(configPath, params.ID); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "node": params.ID}
}

func selectNode(configPath string, raw json.RawMessage) map[string]any {
	params, err := decodeIDParams(raw)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	cfg, err := managerconfig.Load(configPath)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	group := cfg.ActiveGroup()
	if group == nil {
		return validationResult(false, runtime.Result{}, fmt.Errorf("active group %q not found", cfg.Manager.ActiveGroup))
	}
	node, ok := cfg.Nodes[params.ID]
	if !ok {
		return validationResult(false, runtime.Result{}, fmt.Errorf("node %q not found", params.ID))
	}
	if !node.Enabled {
		return validationResult(false, runtime.Result{}, fmt.Errorf("node %q is disabled", params.ID))
	}
	if !nodeAvailableForGroup(node, *group) {
		return validationResult(false, runtime.Result{}, fmt.Errorf("node %q is not available in active group %q", params.ID, cfg.Manager.ActiveGroup))
	}
	if err := managerconfig.SelectNode(configPath, cfg.Manager.ActiveGroup, params.ID); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{"ok": true, "active_group": cfg.Manager.ActiveGroup, "node": params.ID}
}

func nodeAvailableForGroup(node managerconfig.Node, group managerconfig.Group) bool {
	if len(group.Subscriptions) == 0 || node.Subscription == "" {
		return true
	}
	for _, subscription := range group.Subscriptions {
		if subscription == node.Subscription {
			return true
		}
	}
	return false
}

func nodePingTest(configPath string, raw json.RawMessage) map[string]any {
	params, err := decodeNodeTestParams(raw)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	cfg, err := managerconfig.Load(configPath)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	node, ok := cfg.Nodes[params.ID]
	if !ok {
		return validationResult(false, runtime.Result{}, fmt.Errorf("node %q not found", params.ID))
	}

	result := health.PingNode(context.Background(), node)
	nodes := map[string]managerconfig.HealthState{
		params.ID: {Health: result.Health, LatencyMS: result.LatencyMS},
	}
	if err := managerconfig.UpdateHealth(configPath, nodes, nil, nil); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}

	response := map[string]any{
		"ok":         result.Error == "",
		"node":       result.ID,
		"health":     result.Health,
		"latency_ms": result.LatencyMS,
		"method":     result.Method,
	}
	if result.Error != "" {
		response["errors"] = []string{result.Error}
	} else {
		response["errors"] = []string{}
	}
	return response
}

func nodeLatencyTest(configPath string, raw json.RawMessage) map[string]any {
	params, err := decodeNodeTestParams(raw)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	cfg, err := managerconfig.Load(configPath)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	node, ok := cfg.Nodes[params.ID]
	if !ok {
		return validationResult(false, runtime.Result{}, fmt.Errorf("node %q not found", params.ID))
	}

	result, err := health.TestNodeURL(context.Background(), node, probeOptions(*cfg, params.URL))
	nodes := map[string]managerconfig.HealthState{
		params.ID: {Health: result.Health, LatencyMS: result.LatencyMS},
	}
	if updateErr := managerconfig.UpdateHealth(configPath, nodes, nil, nil); updateErr != nil {
		return validationResult(false, runtime.Result{}, updateErr)
	}

	response := map[string]any{
		"ok":         err == nil,
		"node":       result.ID,
		"url":        firstNonEmpty(params.URL, health.DefaultTestURL),
		"health":     result.Health,
		"latency_ms": result.LatencyMS,
		"method":     result.Method,
	}
	if err != nil {
		response["errors"] = []string{err.Error()}
	} else {
		response["errors"] = []string{}
	}
	return response
}

func healthCheck(configPath string) map[string]any {
	cfg, err := managerconfig.Load(configPath)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	result := health.CheckURL(context.Background(), *cfg, probeOptions(*cfg, ""))
	nodes, groups, subscriptions := health.ToHealthStates(result)
	if err := managerconfig.UpdateHealth(configPath, nodes, groups, subscriptions); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	return map[string]any{
		"ok":            true,
		"nodes":         result.Nodes,
		"groups":        result.Groups,
		"subscriptions": result.Subscriptions,
	}
}

// nodesURLTest runs a real, through-the-proxy delay test against every node
// concurrently (one throwaway sing-box instance, parallel Clash API delay
// calls) and persists the per-node results.
func nodesURLTest(configPath string, raw json.RawMessage) map[string]any {
	var params LatencyParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &params); err != nil {
			return validationResult(false, runtime.Result{}, err)
		}
	}
	cfg, err := managerconfig.Load(configPath)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	nodes := make([]managerconfig.Node, 0, len(cfg.Nodes))
	for _, node := range cfg.Nodes {
		nodes = append(nodes, node)
	}
	results := health.ProbeNodes(context.Background(), probeOptions(*cfg, params.URL), nodes)

	states := make(map[string]managerconfig.HealthState, len(results))
	list := make([]health.EndpointResult, 0, len(results))
	for id, result := range results {
		states[id] = managerconfig.HealthState{Health: result.Health, LatencyMS: result.LatencyMS}
		list = append(list, result)
	}
	if err := managerconfig.UpdateHealth(configPath, states, nil, nil); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	return map[string]any{"ok": true, "nodes": list, "tested": len(list)}
}

// probeOptions builds the real-test configuration from the manager config. The
// test URL falls back to the health package default when the caller omits it.
func probeOptions(cfg managerconfig.Config, testURL string) health.ProbeOptions {
	return health.ProbeOptions{
		Binary:   cfg.Manager.SingBoxBinary,
		TestURL:  testURL,
		Resolver: render.BootstrapResolver(cfg),
	}
}

func latencyTest(raw json.RawMessage) map[string]any {
	var params LatencyParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &params); err != nil {
			return validationResult(false, runtime.Result{}, err)
		}
	}
	result, err := health.TestURL(context.Background(), params.URL)
	response := map[string]any{
		"ok":         err == nil,
		"url":        result.ID,
		"health":     result.Health,
		"latency_ms": result.LatencyMS,
	}
	if err != nil {
		response["errors"] = []string{err.Error()}
	} else {
		response["errors"] = []string{}
	}
	return response
}

func dnsTest(configPath string, raw json.RawMessage) map[string]any {
	var params DNSTestParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &params); err != nil {
			return validationResult(false, runtime.Result{}, err)
		}
	}
	if params.Server == "" {
		return validationResult(false, runtime.Result{}, fmt.Errorf("server is required"))
	}
	cfg, err := managerconfig.Load(configPath)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	server, ok := cfg.DNSServers[params.Server]
	if !ok {
		return validationResult(false, runtime.Result{}, fmt.Errorf("dns server %q not found", params.Server))
	}
	result, err := health.TestDNS(context.Background(), server, params.Domain)
	response := map[string]any{
		"ok":         err == nil,
		"server":     result.ID,
		"domain":     params.Domain,
		"health":     result.Health,
		"latency_ms": result.LatencyMS,
	}
	if err != nil {
		response["errors"] = []string{err.Error()}
	} else {
		response["errors"] = []string{}
	}
	return response
}

func validateRuntimeConfig(configPath string) map[string]any {
	cfg, err := managerconfig.Load(configPath)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}

	result, err := runtime.Validate(*cfg, runtime.DefaultPaths, render.Render)
	response := validationResult(err == nil, result, err)
	response["warnings"] = dnsWarnings(*cfg)
	return response
}

func controlRuntime(configPath string, action runtime.Action) map[string]any {
	cfg, err := managerconfig.Load(configPath)
	if err != nil {
		return validationResult(false, runtime.Result{}, err)
	}

	result, err := runtime.Control(*cfg, action, runtime.DefaultPaths, render.Render)
	response := validationResult(err == nil, result, err)
	if result.Message != "" {
		response["message"] = result.Message
	}
	if result.PID > 0 {
		response["pid"] = result.PID
	}
	return response
}

// startRuntime brings the proxy up and clears the management-only hold, so the
// supervisor keeps it running and a reboot restores it.
func startRuntime(configPath string) map[string]any {
	_ = managerconfig.SetManagerPaused(configPath, false)
	return controlRuntime(configPath, runtime.ActionStart)
}

// restartRuntime restarts the proxy and clears the management-only hold.
func restartRuntime(configPath string) map[string]any {
	_ = managerconfig.SetManagerPaused(configPath, false)
	return controlRuntime(configPath, runtime.ActionRestart)
}

// stopRuntime takes the proxy down and engages the management-only hold, so
// neither the supervisor nor a reboot brings it back until an explicit start.
// This is the LAN-safety guarantee: stopping stays stopped.
func stopRuntime(configPath string) map[string]any {
	result := controlRuntime(configPath, runtime.ActionStop)
	_ = managerconfig.SetManagerPaused(configPath, true)
	return result
}

// setManagerPaused toggles the management-only hold and reconciles the data path
// immediately: pausing tears the proxy down, resuming brings it back when the
// manager is enabled.
func setManagerPaused(configPath string, raw json.RawMessage) map[string]any {
	var params struct {
		Paused bool `json:"paused"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &params); err != nil {
			return validationResult(false, runtime.Result{}, err)
		}
	}
	if err := managerconfig.SetManagerPaused(configPath, params.Paused); err != nil {
		return validationResult(false, runtime.Result{}, err)
	}
	if params.Paused {
		controlRuntime(configPath, runtime.ActionStop)
	} else if cfg, err := managerconfig.Load(configPath); err == nil && cfg.Manager.Enabled {
		controlRuntime(configPath, runtime.ActionStart)
	}
	return map[string]any{"ok": true, "paused": params.Paused}
}

func validationResult(ok bool, result runtime.Result, err error) map[string]any {
	errors := []string{}
	if err != nil {
		errors = append(errors, managerconfig.ErrorStrings(err)...)
	}

	response := map[string]any{
		"ok":             ok,
		"errors":         errors,
		"generated_path": result.GeneratedPath,
		"runtime_path":   result.RuntimePath,
		"nftables_path":  result.NftablesPath,
		"check_output":   strings.TrimSpace(result.CheckOutput),
	}
	return response
}

func loadConfig(path string) (ManagerConfig, error) {
	cfg, err := managerconfig.Load(path)
	if err != nil {
		return defaultConfig(), err
	}
	return compactConfig(*cfg), nil
}

func compactConfig(cfg managerconfig.Config) ManagerConfig {
	group := cfg.ActiveGroup()
	selected := ""
	strategy := "manual"
	healthState := "unknown"
	latency := 0
	if group != nil {
		selected = group.SelectedNode
		strategy = group.Strategy
		healthState = group.Health
		latency = group.LatencyMS
		if selected != "" {
			if node, ok := cfg.Nodes[selected]; ok {
				if node.Health != "" {
					healthState = node.Health
				}
				if node.LatencyMS > 0 {
					latency = node.LatencyMS
				}
			}
		}
	}
	return ManagerConfig{
		Enabled:       cfg.Manager.Enabled,
		Paused:        cfg.Manager.Paused,
		ActiveGroup:   cfg.Manager.ActiveGroup,
		RuntimeMode:   cfg.Manager.RuntimeMode,
		SelectedNode:  selected,
		Strategy:      strategy,
		Health:        healthState,
		LatencyMS:     latency,
		SocketPath:    cfg.Manager.SocketPath,
		SingBoxBinary: cfg.Manager.SingBoxBinary,
		TProxyEnabled: cfg.Transparent.Active(),
		DNSHijack:     cfg.Transparent.DNSHijack,
		KillSwitch:    cfg.Transparent.KillSwitch,
		TUNEnabled:    cfg.TUN.Enabled,
	}
}

func defaultConfig() ManagerConfig {
	cfg := managerconfig.DefaultConfig()
	return compactConfig(cfg)
}

func collectStatus(cfg ManagerConfig) Status {
	pid := managedRuntimePID(runtime.DefaultPaths)
	memoryKB := uint64(0)
	if pid > 0 {
		memoryKB = readRSS(pid)
	}
	stats := collectRuntimeStats()

	selected := cfg.SelectedNode
	if selected == "" {
		selected = "auto"
	}

	return Status{
		Daemon:             true,
		ManagerEnabled:     cfg.Enabled,
		ManagerPaused:      cfg.Paused,
		Running:            pid > 0,
		SingBoxPID:         pid,
		ActiveGroup:        cfg.ActiveGroup,
		SelectedProfile:    cfg.ActiveGroup,
		SelectedOutbound:   selected,
		RuntimeMode:        cfg.RuntimeMode,
		Strategy:           cfg.Strategy,
		Health:             cfg.Health,
		ActiveSubscription: "",
		LatencyMS:          cfg.LatencyMS,
		MemoryKB:           memoryKB,
		CPUPercent:         "0",
		Connections:        stats.Connections,
		RxBytes:            stats.RxBytes,
		TxBytes:            stats.TxBytes,
		TProxyEnabled:      cfg.TProxyEnabled,
		DNSHijack:          cfg.DNSHijack,
		KillSwitch:         cfg.KillSwitch,
		NftablesInclude:    runtime.DefaultPaths.NftablesInclude,
		TUNEnabled:         cfg.TUNEnabled,
		StaleDataPath:      pid == 0 && runtime.DataPathActive(),
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// localProxyAddr returns the local mixed-inbound address ("127.0.0.1:port")
// when sing-box is running, so the daemon can route its own outbound HTTP
// (e.g. rule-set downloads) through the tunnel. Empty means "go direct".
func localProxyAddr(cfg managerconfig.Config) string {
	if managedRuntimePID(runtime.DefaultPaths) == 0 {
		return ""
	}
	if cfg.Manager.MixedPort <= 0 {
		return ""
	}
	return fmt.Sprintf("127.0.0.1:%d", cfg.Manager.MixedPort)
}

// applyMutation reloads the running sing-box so a just-saved config change
// takes effect immediately. It is a no-op when the change failed or nothing is
// running, and it never turns a successful save into a failure: reload trouble
// is reported via the "reloaded"/"reload_error" fields, not "ok".
func applyMutation(configPath string, response map[string]any) map[string]any {
	if response == nil {
		return response
	}
	if ok, _ := response["ok"].(bool); !ok {
		return response
	}
	if managedRuntimePID(runtime.DefaultPaths) == 0 {
		response["reloaded"] = false
		return response
	}
	cfg, err := managerconfig.Load(configPath)
	if err != nil {
		log.Printf("auto-reload skipped: %v", err)
		response["reloaded"] = false
		response["reload_error"] = err.Error()
		return response
	}
	if _, err := runtime.Control(*cfg, runtime.ActionReload, runtime.DefaultPaths, render.Render); err != nil {
		log.Printf("auto-reload after config change failed: %v", err)
		response["reloaded"] = false
		response["reload_error"] = err.Error()
		return response
	}
	response["reloaded"] = true
	return response
}

func statusUnavailable(cfg ManagerConfig, err error) Status {
	status := collectStatus(cfg)
	status.Daemon = false
	return status
}

func managedRuntimePID(paths runtime.Paths) int {
	pid := runtime.RunningPID(paths)
	if pid == 0 || !processHasArg(pid, paths.RuntimeConfig) {
		return 0
	}
	return pid
}

func processHasArg(pid int, arg string) bool {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return false
	}
	return cmdlineHasArg(data, arg)
}

func cmdlineHasArg(data []byte, arg string) bool {
	for _, part := range strings.Split(strings.TrimRight(string(data), "\x00"), "\x00") {
		if part == arg {
			return true
		}
	}
	return false
}

func findProcess(name string) int {
	out, err := exec.Command("pidof", name).Output()
	if err != nil {
		return 0
	}
	for _, part := range strings.Fields(string(out)) {
		pid, err := strconv.Atoi(part)
		if err == nil && pid > 0 {
			return pid
		}
	}
	return 0
}

func readRSS(pid int) uint64 {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "VmRSS:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0
		}
		value, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return 0
		}
		return value
	}
	return 0
}

func collectRuntimeStats() RuntimeStats {
	rx, tx := readTrafficCounters()
	return RuntimeStats{
		Connections: readConnectionCount(),
		RxBytes:     rx,
		TxBytes:     tx,
	}
}

func readTrafficCounters() (uint64, uint64) {
	data, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return 0, 0
	}
	var rx, tx uint64
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.Contains(line, ":") {
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		if strings.TrimSpace(parts[0]) == "lo" {
			continue
		}
		fields := strings.Fields(parts[1])
		if len(fields) < 16 {
			continue
		}
		in, _ := strconv.ParseUint(fields[0], 10, 64)
		out, _ := strconv.ParseUint(fields[8], 10, 64)
		rx += in
		tx += out
	}
	return rx, tx
}

func readConnectionCount() int {
	return countEstablishedTCP("/proc/net/tcp") + countEstablishedTCP("/proc/net/tcp6")
}

func countEstablishedTCP(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	count := 0
	for i, line := range strings.Split(string(data), "\n") {
		if i == 0 {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 4 && fields[3] == "01" {
			count++
		}
	}
	return count
}

func readManagerLogs(lines int) string {
	out, err := exec.Command("logread", "-e", "singbox-manager", "-l", strconv.Itoa(lines)).Output()
	if err == nil && len(strings.TrimSpace(string(out))) > 0 {
		return tailLines(string(out), lines)
	}
	return tailFilteredFile("/var/log/messages", "singbox-manager", lines)
}

func tailFilteredFile(path string, needle string, lines int) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	matched := []string{}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.Contains(line, needle) {
			matched = append(matched, line)
		}
	}
	return strings.Join(lastStrings(matched, lines), "\n")
}

func tailLines(text string, lines int) string {
	return strings.Join(lastStrings(strings.Split(strings.TrimRight(text, "\n"), "\n"), lines), "\n")
}

func lastStrings(values []string, n int) []string {
	if n <= 0 || len(values) <= n {
		return values
	}
	return values[len(values)-n:]
}

func discoverDevices() []Device {
	return collectDevices(
		parseDHCPLeases("/tmp/dhcp.leases"),
		parseARP("/proc/net/arp"),
		infraAddrs("/proc/net/route"),
	)
}

// collectDevices merges DHCP leases with ARP neighbours into a deduplicated,
// sorted device list, dropping infrastructure addresses (the router's own
// IPs, subnet broadcasts and gateways) and anything that is not a routable
// unicast host — those are never end-user LAN devices a user would pick.
func collectDevices(leases, arp []Device, skip map[string]bool) []Device {
	byIP := map[string]Device{}
	for _, device := range leases {
		byIP[device.IP] = device
	}
	for _, device := range arp {
		if existing, ok := byIP[device.IP]; ok {
			if existing.MAC == "" {
				existing.MAC = device.MAC
				byIP[device.IP] = existing
			}
			continue
		}
		byIP[device.IP] = device
	}
	devices := make([]Device, 0, len(byIP))
	for _, device := range byIP {
		if skip[device.IP] || !isPickableHostIP(device.IP) {
			continue
		}
		devices = append(devices, device)
	}
	sort.Slice(devices, func(i, j int) bool {
		return devices[i].IP < devices[j].IP
	})
	return devices
}

// infraAddrs returns the set of addresses the device picker hides: every
// router interface IP, the broadcast address of each local IPv4 subnet, and
// the default gateway(s) read from routePath (/proc/net/route).
func infraAddrs(routePath string) map[string]bool {
	skip := map[string]bool{}
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, addr := range addrs {
				ipNet, ok := addr.(*net.IPNet)
				if !ok {
					continue
				}
				if ip := ipNet.IP.String(); ip != "<nil>" {
					skip[ip] = true
				}
				if bcast := broadcastIP(ipNet); bcast != "" {
					skip[bcast] = true
				}
			}
		}
	}
	for _, gw := range defaultGateways(routePath) {
		skip[gw] = true
	}
	return skip
}

// broadcastIP returns the directed-broadcast address of an IPv4 network, or
// "" for IPv6 networks (which have no broadcast).
func broadcastIP(ipNet *net.IPNet) string {
	ip4 := ipNet.IP.To4()
	if ip4 == nil {
		return ""
	}
	mask := ipNet.Mask
	if len(mask) == net.IPv6len {
		mask = mask[12:]
	}
	if len(mask) != net.IPv4len {
		return ""
	}
	bcast := make(net.IP, net.IPv4len)
	for i := 0; i < net.IPv4len; i++ {
		bcast[i] = ip4[i] | ^mask[i]
	}
	return bcast.String()
}

// defaultGateways parses /proc/net/route for default-route (0.0.0.0) gateways
// and returns them as dotted-quad strings.
func defaultGateways(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	gateways := []string{}
	for i, line := range strings.Split(string(data), "\n") {
		if i == 0 {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[1] != "00000000" {
			continue
		}
		if gw := decodeRouteIP(fields[2]); gw != "" {
			gateways = append(gateways, gw)
		}
	}
	return gateways
}

// decodeRouteIP decodes the little-endian hex IPv4 address used in the
// Gateway/Destination columns of /proc/net/route.
func decodeRouteIP(hexStr string) string {
	if len(hexStr) != 8 {
		return ""
	}
	raw, err := hex.DecodeString(hexStr)
	if err != nil || len(raw) != 4 {
		return ""
	}
	return net.IPv4(raw[3], raw[2], raw[1], raw[0]).String()
}

// isPickableHostIP reports whether an address is a normal routable host a user
// would assign a per-device override to — rejecting the unspecified, loopback,
// link-local, multicast and limited-broadcast ranges.
func isPickableHostIP(s string) bool {
	ip := net.ParseIP(s)
	if ip == nil {
		return false
	}
	if ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return false
	}
	if ip4 := ip.To4(); ip4 != nil && ip4.Equal(net.IPv4bcast) {
		return false
	}
	return true
}

func parseDHCPLeases(path string) []Device {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	devices := []Device{}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		name := ""
		if len(fields) >= 4 && fields[3] != "*" {
			name = fields[3]
		}
		devices = append(devices, Device{
			IP:     fields[2],
			MAC:    fields[1],
			Name:   name,
			Source: "dhcp",
		})
	}
	return devices
}

func parseARP(path string) []Device {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	devices := []Device{}
	for i, line := range strings.Split(string(data), "\n") {
		if i == 0 {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 || fields[3] == "00:00:00:00:00:00" {
			continue
		}
		devices = append(devices, Device{
			IP:     fields[0],
			MAC:    fields[3],
			Source: "arp",
		})
	}
	return devices
}

func decodeIDParams(raw json.RawMessage) (IDParams, error) {
	var params IDParams
	if len(raw) == 0 {
		return params, fmt.Errorf("id is required")
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return params, err
	}
	if params.ID == "" {
		return params, fmt.Errorf("id is required")
	}
	return params, nil
}

func decodeNodeTestParams(raw json.RawMessage) (NodeTestParams, error) {
	var params NodeTestParams
	if len(raw) == 0 {
		return params, fmt.Errorf("id is required")
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return params, err
	}
	if params.ID == "" {
		return params, fmt.Errorf("id is required")
	}
	return params, nil
}

func decodeImportPayload(raw json.RawMessage) (ImportPayload, error) {
	var envelope struct {
		Request *ImportPayload `json:"request"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil && envelope.Request != nil {
		return *envelope.Request, nil
	}

	var payload ImportPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ImportPayload{}, err
	}
	return payload, nil
}

func decodeSubscription(raw json.RawMessage) (managerconfig.Subscription, string, error) {
	var envelope struct {
		Subscription *SubscriptionPayload `json:"subscription"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil && envelope.Subscription != nil {
		subscription := subscriptionFromPayload(*envelope.Subscription)
		return subscription, envelope.Subscription.Group, nil
	}

	var payload SubscriptionPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return managerconfig.Subscription{}, "", err
	}
	return subscriptionFromPayload(payload), payload.Group, nil
}

func decodeNode(raw json.RawMessage) (managerconfig.Node, error) {
	var envelope struct {
		Node *NodePayload `json:"node"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil && envelope.Node != nil {
		return nodeFromPayload(*envelope.Node), nil
	}

	var payload NodePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return managerconfig.Node{}, err
	}
	return nodeFromPayload(payload), nil
}

func decodeGroup(raw json.RawMessage) (managerconfig.Group, error) {
	var envelope struct {
		Group *GroupPayload `json:"group"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil && envelope.Group != nil {
		return groupFromPayload(*envelope.Group), nil
	}

	var payload GroupPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return managerconfig.Group{}, err
	}
	return groupFromPayload(payload), nil
}

func decodeDNSRule(raw json.RawMessage) (managerconfig.DNSRule, error) {
	var envelope struct {
		Rule *DNSRulePayload `json:"rule"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil && envelope.Rule != nil {
		return dnsRuleFromPayload(*envelope.Rule), nil
	}

	var payload DNSRulePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return managerconfig.DNSRule{}, err
	}
	return dnsRuleFromPayload(payload), nil
}

func decodeDNSServer(raw json.RawMessage) (managerconfig.DNSServer, error) {
	var envelope struct {
		Server *DNSServerPayload `json:"server"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil && envelope.Server != nil {
		return dnsServerFromPayload(*envelope.Server), nil
	}

	var payload DNSServerPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return managerconfig.DNSServer{}, err
	}
	return dnsServerFromPayload(payload), nil
}

func decodeRouteRule(raw json.RawMessage) (managerconfig.RouteRule, error) {
	var envelope struct {
		Rule *RouteRulePayload `json:"rule"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil && envelope.Rule != nil {
		return routeRuleFromPayload(*envelope.Rule), nil
	}

	var payload RouteRulePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return managerconfig.RouteRule{}, err
	}
	return routeRuleFromPayload(payload), nil
}

func decodeRuleSet(raw json.RawMessage) (managerconfig.RuleSet, error) {
	var envelope struct {
		RuleSet *RuleSetPayload `json:"ruleset"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil && envelope.RuleSet != nil {
		return ruleSetFromPayload(*envelope.RuleSet), nil
	}

	var payload RuleSetPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return managerconfig.RuleSet{}, err
	}
	return ruleSetFromPayload(payload), nil
}

func decodeTransparent(raw json.RawMessage) (TransparentPayload, error) {
	var envelope struct {
		Transparent *TransparentPayload `json:"transparent"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil && envelope.Transparent != nil {
		return *envelope.Transparent, nil
	}
	var payload TransparentPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return TransparentPayload{}, err
	}
	return payload, nil
}

func decodeTUN(raw json.RawMessage) (TUNPayload, error) {
	var envelope struct {
		TUN *TUNPayload `json:"tun"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil && envelope.TUN != nil {
		return *envelope.TUN, nil
	}
	var payload TUNPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return TUNPayload{}, err
	}
	return payload, nil
}

func isRemoteSubscriptionInput(input string) bool {
	lower := strings.ToLower(strings.TrimSpace(input))
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

func generatedImportID(seed string) string {
	hash := sha1.Sum([]byte(seed))
	suffix := hex.EncodeToString(hash[:])[:8]
	candidate := strings.ToLower(seed)
	if isRemoteSubscriptionInput(candidate) {
		candidate = strings.TrimPrefix(candidate, "https://")
		candidate = strings.TrimPrefix(candidate, "http://")
	}
	if idx := strings.IndexAny(candidate, "/?#"); idx >= 0 {
		candidate = candidate[:idx]
	}
	candidate = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r
		case r >= '0' && r <= '9':
			return r
		default:
			return '_'
		}
	}, candidate)
	candidate = strings.Trim(candidate, "_")
	if candidate == "" || len(candidate) > 32 {
		candidate = "import"
	}
	return fmt.Sprintf("%s_%s", candidate, suffix)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func mustMarshal(value any) json.RawMessage {
	data, _ := json.Marshal(value)
	return data
}

func subscriptionFromPayload(payload SubscriptionPayload) managerconfig.Subscription {
	enabled := true
	if payload.Enabled != nil {
		enabled = *payload.Enabled
	}
	name := payload.Name
	if name == "" {
		name = payload.ID
	}
	return managerconfig.Subscription{
		ID:             payload.ID,
		Enabled:        enabled,
		Name:           name,
		URL:            payload.URL,
		Format:         payload.Format,
		UpdateInterval: payload.UpdateInterval,
		Health:         "unknown",
	}
}

func nodeFromPayload(payload NodePayload) managerconfig.Node {
	enabled := true
	if payload.Enabled != nil {
		enabled = *payload.Enabled
	}
	name := payload.Name
	if name == "" {
		name = payload.ID
	}
	tag := payload.Tag
	if tag == "" {
		tag = payload.ID
	}
	return managerconfig.Node{
		ID:               payload.ID,
		Enabled:          enabled,
		Name:             name,
		Type:             payload.Type,
		Address:          payload.Address,
		Server:           payload.Server,
		Port:             payload.Port,
		UUID:             payload.UUID,
		Password:         payload.Password,
		Method:           payload.Method,
		Security:         payload.Security,
		TLS:              payload.TLS,
		Flow:             payload.Flow,
		Transport:        payload.Transport,
		Host:             payload.Host,
		Path:             payload.Path,
		SNI:              payload.SNI,
		ALPN:             payload.ALPN,
		Insecure:         payload.Insecure,
		RealityPublicKey: payload.RealityPublicKey,
		RealityShortID:   payload.RealityShortID,
		Fingerprint:      payload.Fingerprint,
		Congestion:       payload.Congestion,
		UDPRelayMode:     payload.UDPRelayMode,
		Tag:              tag,
		Subscription:     payload.Subscription,
	}
}

func groupFromPayload(payload GroupPayload) managerconfig.Group {
	return managerconfig.Group{
		ID:            payload.ID,
		Name:          firstNonEmpty(payload.Name, payload.ID),
		Strategy:      payload.Strategy,
		RouteFinal:    payload.RouteFinal,
		DNSFinal:      payload.DNSFinal,
		SelectedNode:  payload.SelectedNode,
		Subscriptions: payload.Subscriptions,
	}
}

func dnsRuleFromPayload(payload DNSRulePayload) managerconfig.DNSRule {
	enabled := true
	if payload.Enabled != nil {
		enabled = *payload.Enabled
	}
	return managerconfig.DNSRule{
		ID:       payload.ID,
		Enabled:  enabled,
		Name:     firstNonEmpty(payload.Name, payload.ID),
		Group:    payload.Group,
		Sources:  payload.Sources,
		RuleSets: payload.RuleSets,
		Server:   payload.Server,
	}
}

func dnsServerFromPayload(payload DNSServerPayload) managerconfig.DNSServer {
	enabled := true
	if payload.Enabled != nil {
		enabled = *payload.Enabled
	}
	name := payload.Name
	if name == "" {
		name = payload.ID
	}
	return managerconfig.DNSServer{
		ID:      payload.ID,
		Enabled: enabled,
		Name:    name,
		Type:    payload.Type,
		Address: payload.Address,
		Detour:  payload.Detour,
	}
}

func routeRuleFromPayload(payload RouteRulePayload) managerconfig.RouteRule {
	enabled := true
	if payload.Enabled != nil {
		enabled = *payload.Enabled
	}
	return managerconfig.RouteRule{
		ID:       payload.ID,
		Enabled:  enabled,
		Name:     firstNonEmpty(payload.Name, payload.ID),
		Group:    payload.Group,
		Sources:  payload.Sources,
		RuleSets: payload.RuleSets,
		Outbound: payload.Outbound,
	}
}

func ruleSetFromPayload(payload RuleSetPayload) managerconfig.RuleSet {
	enabled := true
	if payload.Enabled != nil {
		enabled = *payload.Enabled
	}
	name := payload.Name
	if name == "" {
		name = payload.ID
	}
	return managerconfig.RuleSet{
		ID:             payload.ID,
		Enabled:        enabled,
		Name:           name,
		Type:           payload.Type,
		Format:         payload.Format,
		URL:            payload.URL,
		Path:           payload.Path,
		UpdateInterval: payload.UpdateInterval,
	}
}

func writeHTTPJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeJSON(value any) {
	_ = json.NewEncoder(os.Stdout).Encode(value)
}
