package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestParseTargets(t *testing.T) {
	tests := []struct {
		name  string
		input string
		count int
		first string
		last  string
	}{
		{name: "single", input: "192.168.1.8", count: 1, first: "192.168.1.8", last: "192.168.1.8"},
		{name: "host bits masked", input: "192.168.1.8/30", count: 2, first: "192.168.1.9", last: "192.168.1.10"},
		{name: "point to point", input: "10.0.0.1/31", count: 2, first: "10.0.0.0", last: "10.0.0.1"},
		{name: "single prefix", input: "10.0.0.1/32", count: 1, first: "10.0.0.1", last: "10.0.0.1"},
		{name: "multiple separators", input: "10.0.0.1，10.0.0.2;10.0.0.3", count: 3, first: "10.0.0.1", last: "10.0.0.3"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ranges, count, err := parseTargets(test.input)
			if err != nil {
				t.Fatal(err)
			}
			if count != test.count {
				t.Fatalf("got %d targets, want %d", count, test.count)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			queue := buildTargetQueue(ctx, ranges)
			first := <-queue
			if first != test.first {
				t.Fatalf("first target = %s, want %s", first, test.first)
			}
			last := first
			for address := range queue {
				last = address
			}
			if last != test.last {
				t.Fatalf("last target = %s, want %s", last, test.last)
			}
		})
	}
}

func TestParseTargetLimits(t *testing.T) {
	if _, count, err := parseTargets("10.0.0.0/16"); err != nil || count != 65534 {
		t.Fatalf("/16: count=%d err=%v", count, err)
	}
	if _, _, err := parseTargets("10.0.0.0/16 10.0.0.1 10.0.0.2 10.0.0.3"); err == nil || !strings.Contains(err.Error(), "最多") {
		t.Fatalf("expected address limit error, got %v", err)
	}
	for _, input := range []string{"", "example.com", "::1", "10.0.0.0/15", "300.1.1.1"} {
		if _, _, err := parseTargets(input); err == nil {
			t.Errorf("expected invalid target %q to fail", input)
		}
	}
}

func TestInvalidScanDoesNotPanic(t *testing.T) {
	for _, concurrency := range []int{-2, 0, 501} {
		updates := Scan(context.Background(), ScanConfig{Targets: "127.0.0.1", Timeout: defaultTimeout * time.Millisecond, Concurrency: concurrency})
		event, ok := <-updates
		if !ok || event.Err == nil {
			t.Fatalf("concurrency %d: expected validation error, got %+v", concurrency, event)
		}
		if _, ok := <-updates; ok {
			t.Fatal("error channel was not closed")
		}
	}
}

func TestScanCancellationCompletes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	updates := Scan(ctx, ScanConfig{Targets: "192.0.2.0/24", Timeout: time.Second, Concurrency: 20})
	cancel()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case event, ok := <-updates:
			if !ok {
				t.Fatal("scan closed without done event")
			}
			if event.Err != nil {
				t.Fatal(event.Err)
			}
			if event.Done {
				if !event.Canceled {
					t.Fatal("done event is not marked canceled")
				}
				if event.Progress < 0 || event.Progress > event.Total {
					t.Fatalf("invalid progress: %+v", event)
				}
				return
			}
		case <-deadline:
			t.Fatal("canceled scan did not finish within 3 seconds")
		}
	}
}

func TestExportCSV(t *testing.T) {
	var output strings.Builder
	err := exportCSV(&output, []PingResult{
		{IP: "192.168.1.1", Alive: true, Latency: 1500 * time.Microsecond},
		{IP: "192.168.1.2", Error: "未收到响应"},
		{IP: "192.168.1.3", Error: "权限不足，请以管理员身份运行"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"192.168.1.1,在线,1.500,", "192.168.1.2,不可达,,未收到响应", "192.168.1.3,错误,,权限不足，请以管理员身份运行"} {
		if !strings.Contains(output.String(), expected) {
			t.Errorf("CSV does not contain %q:\n%s", expected, output.String())
		}
	}
}
