package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	cdn_ranges "github.com/taythebot/cdn-ranges"
)

var _ Provider = (*F5)(nil)

type F5 struct{}

// F5 publishes this manifest for firewall automation. The HTML reference
// page links to it. Only regional edges and the content-distribution
// network are client-facing CDN ranges; log receivers, DNS health checks
// and bot-defense egress are not.
const f5RangesURL = "https://docs.f5.com/distributed-cloud/reference/ips-domains.json"

func (p *F5) Name() string {
	return "F5"
}

func (p *F5) Fetch(ctx context.Context) ([]string, []string, error) {
	resp, err := cdn_ranges.HttpGetF5(ctx, f5RangesURL)
	if err != nil {
		return nil, nil, err
	}
	return parseF5Manifest(resp)
}

type f5Manifest struct {
	Services struct {
		RegionalEdges struct {
			Regions map[string]f5Prefixes `json:"regions"`
		} `json:"regional_edges"`
		CDN f5Prefixes `json:"cdn"`
	} `json:"services"`
}

type f5Prefixes struct {
	IPv4CIDRs []string `json:"ipv4_cidrs"`
	IPv6CIDRs []string `json:"ipv6_cidrs"`
	IPv4IPs   []string `json:"ipv4_ips"`
	IPv6IPs   []string `json:"ipv6_ips"`
}

func (p f5Prefixes) appendTo(out []string) []string {
	out = append(out, p.IPv4CIDRs...)
	out = append(out, p.IPv6CIDRs...)
	out = append(out, p.IPv4IPs...)
	out = append(out, p.IPv6IPs...)
	return out
}

// parseF5Manifest returns the regional-edge and CDN prefixes. Address
// families are left mixed; Sanitize splits them.
func parseF5Manifest(body []byte) ([]string, []string, error) {
	var manifest f5Manifest
	if err := json.Unmarshal(body, &manifest); err != nil {
		return nil, nil, fmt.Errorf("failed to unmarshal json: %w", err)
	}

	var ranges []string
	for _, region := range manifest.Services.RegionalEdges.Regions {
		ranges = region.appendTo(ranges)
	}
	ranges = manifest.Services.CDN.appendTo(ranges)

	if len(ranges) == 0 {
		return nil, nil, errors.New("no regional edge or CDN ranges in manifest; layout may have changed")
	}
	return ranges, nil, nil
}
