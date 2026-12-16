package render

import (
	"encoding/json"
	"testing"

	managerconfig "github.com/openwrt-singbox/singbox-manager/internal/config"
)

func TestVMessSecurityTLSIsNotRenderedAsCipher(t *testing.T) {
	// A VMess node whose share link put "tls" in the security field must not emit
	// security:"tls" (an invalid cipher sing-box rejects); TLS goes in the TLS block.
	ob, err := renderNodeOutbound(managerconfig.Node{
		ID: "v", Type: "vmess", Server: "example.com", Port: 443, UUID: "u",
		Security: "tls", TLS: true,
	})
	if err != nil {
		t.Fatalf("render vmess: %v", err)
	}
	if _, ok := ob["security"]; ok {
		t.Fatalf("expected no vmess cipher for security=tls, got %v", ob["security"])
	}
	if _, ok := ob["tls"]; !ok {
		t.Fatal("expected TLS block to be rendered for a TLS vmess node")
	}

	// A genuine cipher is preserved.
	ob, err = renderNodeOutbound(managerconfig.Node{
		ID: "v2", Type: "vmess", Server: "example.com", Port: 443, UUID: "u",
		Security: "aes-128-gcm",
	})
	if err != nil {
		t.Fatalf("render vmess: %v", err)
	}
	if ob["security"] != "aes-128-gcm" {
		t.Fatalf("expected cipher preserved, got %v", ob["security"])
	}
}

func TestRenderVLESSRealityEmitsRealityAndUTLS(t *testing.T) {
	ob, err := renderNodeOutbound(managerconfig.Node{
		ID: "r", Type: "vless", Server: "example.com", Port: 9443, UUID: "u",
		Security: "reality", SNI: "www.speedtest.net",
		RealityPublicKey: "PUBKEY", RealityShortID: "sid123", Fingerprint: "chrome",
		Insecure: true,
	})
	if err != nil {
		t.Fatalf("render reality: %v", err)
	}
	tls, ok := ob["tls"].(map[string]any)
	if !ok {
		t.Fatal("expected tls block")
	}
	reality, ok := tls["reality"].(map[string]any)
	if !ok {
		t.Fatal("expected reality block")
	}
	if reality["public_key"] != "PUBKEY" || reality["short_id"] != "sid123" {
		t.Fatalf("reality params not rendered: %v", reality)
	}
	utls, ok := tls["utls"].(map[string]any)
	if !ok || utls["fingerprint"] != "chrome" {
		t.Fatalf("expected utls fingerprint chrome, got %v", tls["utls"])
	}
	// Reality is incompatible with insecure; it must be dropped.
	if _, ok := tls["insecure"]; ok {
		t.Fatal("insecure must not be set alongside reality")
	}
}

func TestRenderRealityDefaultsFingerprintToChrome(t *testing.T) {
	ob, _ := renderNodeOutbound(managerconfig.Node{
		ID: "r", Type: "vless", Server: "e.com", Port: 443, UUID: "u",
		Security: "reality", RealityPublicKey: "PK",
	})
	tls := ob["tls"].(map[string]any)
	utls, ok := tls["utls"].(map[string]any)
	if !ok || utls["fingerprint"] != "chrome" {
		t.Fatalf("expected default chrome fingerprint, got %v", tls["utls"])
	}
}

func TestBuildProbeConfigRendersNodesAndSkipsUnsupported(t *testing.T) {
	nodes := []managerconfig.Node{
		{ID: "ok", Enabled: true, Type: "vless", Server: "example.com", Port: 443, UUID: "u", TLS: true, Transport: "ws", Path: "/p", Tag: "ok"},
		{ID: "bad", Enabled: true, Type: "vless", Server: "example.com", Port: 443, UUID: "u", Transport: "xhttp"},
		{ID: "off", Enabled: false, Type: "vless", Server: "example.com", Port: 443, UUID: "u"},
	}

	data, tags, skipped, err := BuildProbeConfig(nodes, ProbeAPI{Listen: "127.0.0.1:19090", Secret: "s3cr3t"}, nil)
	if err != nil {
		t.Fatalf("build probe config: %v", err)
	}
	if tags["ok"] != "ok" {
		t.Fatalf("expected renderable node to map to its tag, got %q", tags["ok"])
	}
	if _, ok := tags["bad"]; ok {
		t.Fatal("unsupported-transport node should not be testable")
	}
	if _, ok := skipped["bad"]; !ok {
		t.Fatal("unsupported-transport node should be reported in skipped")
	}
	if _, ok := tags["off"]; ok {
		t.Fatal("disabled node should be excluded")
	}

	var document struct {
		Outbounds    []map[string]any `json:"outbounds"`
		Experimental struct {
			ClashAPI struct {
				ExternalController string `json:"external_controller"`
				Secret             string `json:"secret"`
			} `json:"clash_api"`
		} `json:"experimental"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("probe config is not valid json: %v", err)
	}
	if document.Experimental.ClashAPI.ExternalController != "127.0.0.1:19090" {
		t.Fatalf("clash api controller not set: %q", document.Experimental.ClashAPI.ExternalController)
	}
	if document.Experimental.ClashAPI.Secret != "s3cr3t" {
		t.Fatalf("clash api secret not set: %q", document.Experimental.ClashAPI.Secret)
	}
	// direct + the single renderable node (sing-box 1.13 has no block outbound).
	if len(document.Outbounds) != 2 {
		t.Fatalf("expected 2 outbounds (direct, ok), got %d", len(document.Outbounds))
	}
}

// The probe must resolve node hostnames with the runtime's bootstrap resolver:
// testing through a different resolver reports nodes healthy that cannot
// connect in use (seen: runtime used a UDP server that dropped the node's
// hostname, the probe used the system resolver and passed).
func TestBuildProbeConfigUsesRuntimeBootstrapResolver(t *testing.T) {
	cfg := targetConfig()
	resolver := BootstrapResolver(cfg)
	if resolver["tag"] != "local_udp" || resolver["server"] != "223.5.5.5" {
		t.Fatalf("bootstrap resolver = %v, want rendered local_udp", resolver)
	}

	nodes := []managerconfig.Node{cfg.Nodes["vless1"]}
	nodes[0].Server = "proxy.example.com"
	data, _, _, err := BuildProbeConfig(nodes, ProbeAPI{Listen: "127.0.0.1:19090"}, resolver)
	if err != nil {
		t.Fatalf("build probe config: %v", err)
	}
	var document struct {
		DNS struct {
			Servers []map[string]any `json:"servers"`
		} `json:"dns"`
		Outbounds []map[string]any `json:"outbounds"`
		Route     struct {
			DefaultDomainResolver string `json:"default_domain_resolver"`
		} `json:"route"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(document.DNS.Servers) != 1 || document.DNS.Servers[0]["server"] != "223.5.5.5" {
		t.Fatalf("probe dns servers = %v, want the runtime bootstrap resolver", document.DNS.Servers)
	}
	if document.Route.DefaultDomainResolver != "local_udp" {
		t.Fatalf("default_domain_resolver = %q", document.Route.DefaultDomainResolver)
	}
	for _, outbound := range document.Outbounds {
		if outbound["domain_resolver"] != "local_udp" {
			t.Fatalf("outbound %v resolves with %v, want local_udp", outbound["tag"], outbound["domain_resolver"])
		}
	}
}

func TestBootstrapResolverFallsBackToSystem(t *testing.T) {
	cfg := targetConfig()
	cfg.DNSServers = map[string]managerconfig.DNSServer{}
	if got := BootstrapResolver(cfg); got["type"] != "local" {
		t.Fatalf("no DNS servers: bootstrap = %v, want system (local)", got)
	}
}
