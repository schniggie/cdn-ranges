package provider

import (
	"context"
	"testing"
)

func TestParseF5ManifestKeepsEdgesOnly(t *testing.T) {
	body := []byte(`{
		"services": {
			"regional_edges": {
				"regions": {
					"americas": {"ipv4_cidrs": ["203.0.113.0/24"], "ipv6_cidrs": ["2001:db8::/32"]},
					"europe": {"ipv4_ips": ["203.0.113.5"]}
				}
			},
			"cdn": {"ipv4_cidrs": ["203.0.113.0/25"]},
			"global_log_receiver": {"ipv4_cidrs": ["198.51.100.0/24"]}
		}
	}`)

	got, v6, err := parseF5Manifest(body)
	if err != nil {
		t.Fatal(err)
	}
	if v6 != nil {
		t.Fatalf("expected mixed list, got ipv6 %v", v6)
	}

	want := map[string]bool{
		"203.0.113.0/24": true,
		"2001:db8::/32":  true,
		"203.0.113.5":    true,
		"203.0.113.0/25": true,
	}
	if len(got) != len(want) {
		t.Fatalf("ranges = %v", got)
	}
	for _, r := range got {
		if !want[r] {
			t.Fatalf("unexpected range %s in %v", r, got)
		}
	}
}

func TestParseF5ManifestRejectsEmpty(t *testing.T) {
	_, _, err := parseF5Manifest([]byte(`{"services":{"cdn":{"ipv4_cidrs":[]}}}`))
	if err == nil {
		t.Fatal("expected error")
	}
	_, _, err = parseF5Manifest([]byte(`not json`))
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestFetchF5Live(t *testing.T) {
	if testing.Short() {
		t.Skip("live F5 fetch")
	}

	v4, _, err := (&F5{}).Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	seen := map[string]bool{}
	for _, r := range v4 {
		seen[r] = true
	}
	if !seen["5.182.215.0/25"] {
		t.Fatalf("missing a published regional edge; got %d ranges", len(v4))
	}
	if seen["193.16.236.64/29"] {
		t.Fatal("included a global log receiver prefix")
	}
	if len(v4) < 40 {
		t.Fatalf("only %d ranges", len(v4))
	}
}
