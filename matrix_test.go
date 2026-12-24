package main

import (
	"testing"
	"time"
)

func TestSubnetBases(t *testing.T) {
	ranges, _, err := parseTargets("10.0.0.0/16")
	if err != nil {
		t.Fatal(err)
	}
	bases := subnetBases(ranges)
	if len(bases) != 256 {
		t.Fatalf("got %d subnet pages, want 256", len(bases))
	}
	if ipv4String(bases[0]) != "10.0.0.0" || ipv4String(bases[255]) != "10.0.255.0" {
		t.Fatalf("unexpected first/last subnet: %s / %s", ipv4String(bases[0]), ipv4String(bases[255]))
	}

	ranges, _, err = parseTargets("192.168.1.1 192.168.1.254")
	if err != nil {
		t.Fatal(err)
	}
	if bases := subnetBases(ranges); len(bases) != 1 {
		t.Fatalf("duplicate subnet pages were not merged: %v", bases)
	}
}

func TestClassifyHost(t *testing.T) {
	tests := []struct {
		name   string
		result PingResult
		found  bool
		target bool
		want   hostVisual
	}{
		{name: "excluded", target: false, want: hostExcluded},
		{name: "pending", target: true, want: hostPending},
		{name: "down", result: PingResult{}, found: true, target: true, want: hostDown},
		{name: "fast", result: PingResult{Alive: true, Latency: 50 * time.Millisecond}, found: true, target: true, want: hostFast},
		{name: "medium", result: PingResult{Alive: true, Latency: 51 * time.Millisecond}, found: true, target: true, want: hostMedium},
		{name: "medium boundary", result: PingResult{Alive: true, Latency: 100 * time.Millisecond}, found: true, target: true, want: hostMedium},
		{name: "slow", result: PingResult{Alive: true, Latency: 101 * time.Millisecond}, found: true, target: true, want: hostSlow},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := classifyHost(test.result, test.found, test.target); got != test.want {
				t.Fatalf("classifyHost() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestDownColorIsDistinctAndRed(t *testing.T) {
	down, _, _ := matrixPalette(hostDown)
	slow, _, _ := matrixPalette(hostSlow)
	if down == slow {
		t.Fatal("down and slow hosts must use different colors")
	}
	if down.R < 200 || down.R < down.G*2 {
		t.Fatalf("down color should be clearly red: %+v", down)
	}
}
