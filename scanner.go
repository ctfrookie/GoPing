package main

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-ping/ping"
)

const (
	defaultConcurrency = 100
	defaultTimeout     = 800
	maxScanAddresses   = 65536
)

// PingResult 记录一次主机探测的最终结果。
type PingResult struct {
	IP      string
	Alive   bool
	Latency time.Duration
	Error   string
}

// ScanConfig 是单次扫描的不可变配置。
type ScanConfig struct {
	Targets     string
	Timeout     time.Duration
	Concurrency int
}

// ScanUpdate 通过事件向界面推送结果，避免后台协程直接操作控件。
type ScanUpdate struct {
	Result   *PingResult
	Progress int
	Total    int
	Done     bool
	Canceled bool
	Err      error
}

type scanEvent = ScanUpdate

type addressRange struct {
	start uint32
	end   uint32
}

// parseTargets 只做解析，不创建协程，校验配置时也不会泄漏后台任务。
func parseTargets(input string) ([]addressRange, int, error) {
	parts := strings.FieldsFunc(input, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；' || r == '\n' || r == '\r' || r == '\t' || r == ' '
	})
	if len(parts) == 0 {
		return nil, 0, errors.New("请输入至少一个扫描目标")
	}
	ranges := make([]addressRange, 0, len(parts))
	var total uint64
	for _, part := range parts {
		start, end, err := targetRange(part)
		if err != nil {
			return nil, 0, err
		}
		total += uint64(end) - uint64(start) + 1
		if total > maxScanAddresses {
			return nil, 0, fmt.Errorf("目标共 %d 个地址，单次最多扫描 %d 个；请缩小网段", total, maxScanAddresses)
		}
		ranges = append(ranges, addressRange{start: start, end: end})
	}
	return ranges, int(total), nil
}

func validateConfig(config ScanConfig) error {
	if strings.TrimSpace(config.Targets) == "" {
		return errors.New("请输入 IPv4 地址或 CIDR 网段")
	}
	if config.Timeout < 100*time.Millisecond || config.Timeout > 10*time.Second {
		return errors.New("超时时间应在 100–10000 毫秒之间")
	}
	if config.Concurrency < 1 || config.Concurrency > 500 {
		return errors.New("并发数应在 1–500 之间")
	}
	_, _, err := parseTargets(config.Targets)
	return err
}

// buildTargetQueue 使用整数边界生成目标，取消时生产者会立即退出。
func buildTargetQueue(ctx context.Context, ranges []addressRange) <-chan string {
	queue := make(chan string)
	go func() {
		defer close(queue)
		for _, bounds := range ranges {
			for value := uint64(bounds.start); value <= uint64(bounds.end); value++ {
				bytes := [4]byte{byte(value >> 24), byte(value >> 16), byte(value >> 8), byte(value)}
				select {
				case queue <- netip.AddrFrom4(bytes).String():
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return queue
}

func targetRange(target string) (uint32, uint32, error) {
	if !strings.Contains(target, "/") {
		address, err := netip.ParseAddr(target)
		if err != nil || !address.Is4() {
			return 0, 0, fmt.Errorf("无效目标 %q：请输入 IPv4 地址或 CIDR", target)
		}
		value := ipv4Value(address)
		return value, value, nil
	}

	prefix, err := netip.ParsePrefix(target)
	if err != nil || !prefix.Addr().Is4() {
		return 0, 0, fmt.Errorf("无效网段 %q：示例为 192.168.1.0/24", target)
	}
	if prefix.Bits() < 16 {
		return 0, 0, fmt.Errorf("网段 %q 大于 /16，请拆分后再扫描", target)
	}
	prefix = prefix.Masked()
	start := ipv4Value(prefix.Addr())
	end := start | ^uint32(0)>>uint(prefix.Bits())
	// /31、/32 的每个地址都是有效端点；其他网段排除网络及广播地址。
	if prefix.Bits() <= 30 {
		start++
		end--
	}
	return start, end, nil
}

func ipv4Value(address netip.Addr) uint32 {
	bytes := address.As4()
	return uint32(bytes[0])<<24 | uint32(bytes[1])<<16 | uint32(bytes[2])<<8 | uint32(bytes[3])
}

// Scan 仅按并发数创建工作协程，进度与结果在同一个临界区发送，保证单调递增。
func Scan(ctx context.Context, config ScanConfig) <-chan scanEvent {
	if err := validateConfig(config); err != nil {
		updates := make(chan scanEvent, 1)
		updates <- scanEvent{Err: err}
		close(updates)
		return updates
	}
	ranges, total, _ := parseTargets(config.Targets)
	updates := make(chan scanEvent, config.Concurrency*2+1)
	go func() {
		defer close(updates)
		queue := buildTargetQueue(ctx, ranges)
		var workers sync.WaitGroup
		var completed int
		var mutex sync.Mutex
		workerCount := config.Concurrency
		if workerCount > total {
			workerCount = total
		}
		workers.Add(workerCount)
		for index := 0; index < workerCount; index++ {
			go func() {
				defer workers.Done()
				for {
					select {
					case <-ctx.Done():
						return
					case address, ok := <-queue:
						if !ok {
							return
						}
						result := pingIP(ctx, address, config.Timeout)
						if ctx.Err() != nil {
							return
						}
						mutex.Lock()
						completed++
						select {
						case updates <- scanEvent{Result: &result, Progress: completed, Total: total}:
							mutex.Unlock()
						case <-ctx.Done():
							mutex.Unlock()
							return
						}
					}
				}
			}()
		}
		workers.Wait()
		// 通道额外预留一个位置，即使界面已停止读取，取消后的完成事件也不会阻塞。
		updates <- scanEvent{Progress: completed, Total: total, Done: true, Canceled: ctx.Err() != nil}
	}()
	return updates
}

func pingIP(ctx context.Context, address string, timeout time.Duration) PingResult {
	result := PingResult{IP: address}
	pinger, err := ping.NewPinger(address)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	pinger.SetPrivileged(runtime.GOOS == "windows")
	pinger.SetNetwork("ip4")
	pinger.Count = 1
	pinger.Timeout = timeout
	done := make(chan error, 1)
	go func() { done <- pinger.Run() }()
	select {
	case <-ctx.Done():
		pinger.Stop()
		<-done
		return result
	case err = <-done:
	}
	if err != nil {
		result.Error = friendlyPingError(err)
		return result
	}
	stats := pinger.Statistics()
	result.Alive = stats.PacketsRecv > 0
	if result.Alive {
		result.Latency = stats.AvgRtt
	}
	return result
}

func friendlyPingError(err error) string {
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "privilege") || strings.Contains(message, "access") || strings.Contains(message, "权限") {
		return "权限不足，请以管理员身份运行"
	}
	return "未收到响应"
}

func localNetworks() string {
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	seen := make(map[string]bool)
	var networks []string
	for _, item := range addresses {
		ipNet, ok := item.(*net.IPNet)
		if !ok || ipNet.IP.To4() == nil || ipNet.IP.IsLoopback() {
			continue
		}
		address, err := netip.ParseAddr(ipNet.IP.String())
		if err != nil {
			continue
		}
		ones, _ := ipNet.Mask.Size()
		if ones < 16 {
			ones = 16
		}
		prefix := netip.PrefixFrom(address, ones).Masked().String()
		if !seen[prefix] {
			seen[prefix] = true
			networks = append(networks, prefix)
		}
	}
	sort.Strings(networks)
	return strings.Join(networks, ", ")
}

func formatDuration(duration time.Duration) string {
	if duration < time.Second {
		return fmt.Sprintf("%d ms", duration.Milliseconds())
	}
	if duration < time.Minute {
		return fmt.Sprintf("%.1f s", duration.Seconds())
	}
	return fmt.Sprintf("%d:%02d", int(duration.Minutes()), int(duration.Seconds())%60)
}

func formatLatency(duration time.Duration) string {
	if duration < time.Millisecond {
		return "< 1 ms"
	}
	return fmt.Sprintf("%.1f ms", float64(duration.Microseconds())/1000)
}

func exportCSV(writer io.Writer, results []PingResult) error {
	csvWriter := csv.NewWriter(writer)
	if err := csvWriter.Write([]string{"IP 地址", "状态", "响应时间 (ms)", "说明"}); err != nil {
		return err
	}
	for _, result := range results {
		status := "不可达"
		latency := ""
		if result.Alive {
			status = "在线"
			latency = fmt.Sprintf("%.3f", float64(result.Latency.Microseconds())/1000)
		} else if result.Error != "" && result.Error != "未收到响应" {
			status = "错误"
		}
		if err := csvWriter.Write([]string{result.IP, status, latency, result.Error}); err != nil {
			return err
		}
	}
	csvWriter.Flush()
	return csvWriter.Error()
}

func saveCSV(path string, results []PingResult) (err error) {
	if directory := filepath.Dir(path); directory != "." {
		if err := os.MkdirAll(directory, 0755); err != nil {
			return fmt.Errorf("创建导出目录失败: %w", err)
		}
	}
	file, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("创建 CSV 文件失败: %w", err)
	}
	defer func() {
		if closeErr := file.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()
	// UTF-8 BOM 让 Windows Excel 正确识别中文表头。
	if _, err = file.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
		return err
	}
	return exportCSV(file, results)
}
