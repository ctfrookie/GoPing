package main

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"gioui.org/app"
	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/font/opentype"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

var (
	colorBackground = color.NRGBA{R: 246, G: 248, B: 252, A: 255}
	colorSurface    = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	colorSidebar    = color.NRGBA{R: 250, G: 251, B: 254, A: 255}
	colorBorder     = color.NRGBA{R: 226, G: 231, B: 240, A: 255}
	colorInk        = color.NRGBA{R: 26, G: 34, B: 51, A: 255}
	colorMuted      = color.NRGBA{R: 105, G: 115, B: 135, A: 255}
	colorPrimary    = color.NRGBA{R: 82, G: 90, B: 218, A: 255}
	colorPrimaryBg  = color.NRGBA{R: 238, G: 239, B: 255, A: 255}
	colorGreen      = color.NRGBA{R: 21, G: 157, B: 113, A: 255}
	colorGreenBg    = color.NRGBA{R: 231, G: 248, B: 240, A: 255}
	colorRed        = color.NRGBA{R: 204, G: 75, B: 85, A: 255}
	colorRedBg      = color.NRGBA{R: 255, G: 239, B: 240, A: 255}
	colorAmber      = color.NRGBA{R: 187, G: 122, B: 28, A: 255}
	colorAmberBg    = color.NRGBA{R: 255, G: 247, B: 228, A: 255}
)

type resultFilter int

type resultSort int

type resultView int

type hostVisual int

const (
	filterAll resultFilter = iota
	filterAlive
	filterDown
)

const (
	sortIP resultSort = iota
	sortLatency
)

const (
	viewMatrix resultView = iota
	viewList
)

const (
	hostPending hostVisual = iota
	hostFast
	hostMedium
	hostSlow
	hostDown
	hostExcluded
)

type exportResult struct {
	path string
	err  error
}

type gui struct {
	window *app.Window
	theme  *material.Theme

	targets     widget.Editor
	timeout     widget.Editor
	concurrency widget.Editor
	start       widget.Clickable
	detect      widget.Clickable
	export      widget.Clickable
	openExport  widget.Clickable
	filters     [3]widget.Clickable
	views       [2]widget.Clickable
	sortButton  widget.Clickable
	previousNet widget.Clickable
	nextNet     widget.Clickable
	aboutButton widget.Clickable
	closeAbout  widget.Clickable
	resultList  widget.List
	matrixList  widget.List
	matrixCells [256]widget.Clickable

	cancel   context.CancelFunc
	incoming chan ScanUpdate
	exports  chan exportResult
	scanning bool
	started  time.Time
	finished time.Time
	total    int
	progress int
	results  []PingResult
	visible  []int
	filter   resultFilter
	sortMode resultSort
	view     resultView

	matrixBases  []uint32
	matrixRanges []addressRange
	matrixIndex  int
	resultLookup map[uint32]PingResult
	hasSelected  bool
	selectedIP   uint32

	message   string
	lastError string
	lastCSV   string
	exporting bool
	about     bool
}

func newGUI(window *app.Window) *gui {
	theme := material.NewTheme()
	faces := gofont.Collection()
	face, customFaces := loadUIFont()
	if len(customFaces) > 0 {
		faces = append(customFaces, faces...)
		theme.Face = face
	}
	theme.Shaper = text.NewShaper(text.WithCollection(faces))
	theme.Palette.Fg = colorInk
	theme.Palette.Bg = colorBackground
	theme.Palette.ContrastBg = colorPrimary
	theme.Palette.ContrastFg = colorSurface

	g := &gui{window: window, theme: theme, incoming: make(chan ScanUpdate, 512), exports: make(chan exportResult, 1), resultLookup: make(map[uint32]PingResult)}
	g.targets.SingleLine = true
	g.targets.Submit = true
	g.timeout.SingleLine = true
	g.timeout.Submit = true
	g.concurrency.SingleLine = true
	g.concurrency.Submit = true
	g.timeout.SetText(strconv.Itoa(defaultTimeout))
	g.concurrency.SetText(strconv.Itoa(defaultConcurrency))
	g.resultList.Axis = layout.Vertical
	g.matrixList.Axis = layout.Vertical
	g.setMatrixTargets(g.targets.Text())
	return g
}

func loadUIFont() (font.Typeface, []font.FontFace) {
	var paths []string
	switch runtime.GOOS {
	case "windows":
		paths = []string{filepath.Join(os.Getenv("WINDIR"), "Fonts", "msyh.ttc"), filepath.Join(os.Getenv("WINDIR"), "Fonts", "simhei.ttf")}
	case "darwin":
		paths = []string{"/System/Library/Fonts/PingFang.ttc", "/System/Library/Fonts/STHeiti Light.ttc"}
	default:
		paths = []string{"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc", "/usr/share/fonts/truetype/wqy/wqy-microhei.ttc"}
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		faces, err := opentype.ParseCollection(data)
		if err == nil && len(faces) > 0 {
			return faces[0].Font.Typeface, faces
		}
	}
	return "", nil
}

func run(window *app.Window) error {
	ui := newGUI(window)
	var ops op.Ops
	for {
		switch event := window.Event().(type) {
		case app.DestroyEvent:
			if ui.cancel != nil {
				ui.cancel()
			}
			return event.Err
		case app.FrameEvent:
			gtx := app.NewContext(&ops, event)
			ui.update(gtx)
			ui.layout(gtx)
			event.Frame(gtx.Ops)
		}
	}
}

func (g *gui) update(gtx layout.Context) {
	for {
		select {
		case event := <-g.incoming:
			g.applyUpdate(event)
		case exported := <-g.exports:
			g.exporting = false
			if exported.err != nil {
				g.lastError = "导出失败：" + exported.err.Error()
			} else {
				g.lastError = ""
				g.lastCSV = exported.path
				g.message = "CSV 已保存到 " + exported.path
			}
		default:
			goto eventsDone
		}
	}

eventsDone:
	for {
		event, ok := g.targets.Update(gtx)
		if !ok {
			break
		}
		if _, submit := event.(widget.SubmitEvent); submit && !g.scanning {
			g.startScan()
		}
		if _, changed := event.(widget.ChangeEvent); changed && !g.scanning {
			g.setMatrixTargets(g.targets.Text())
		}
	}
	if g.detect.Clicked(gtx) && !g.scanning {
		if networks := localNetworks(); networks != "" {
			g.targets.SetText(networks)
			g.message = "已填入本机所在网段"
			g.lastError = ""
		} else {
			g.lastError = "未检测到可用的本地 IPv4 网段"
		}
	}
	if g.start.Clicked(gtx) {
		if g.scanning {
			g.stopScan()
		} else {
			g.startScan()
		}
	}
	for index := range g.filters {
		if g.filters[index].Clicked(gtx) {
			g.filter = resultFilter(index)
			g.rebuildVisible()
		}
	}
	for index := range g.views {
		if g.views[index].Clicked(gtx) {
			g.view = resultView(index)
		}
	}
	if g.previousNet.Clicked(gtx) && g.matrixIndex > 0 {
		g.matrixIndex--
		g.hasSelected = false
	}
	if g.nextNet.Clicked(gtx) && g.matrixIndex+1 < len(g.matrixBases) {
		g.matrixIndex++
		g.hasSelected = false
	}
	if len(g.matrixBases) > 0 {
		base := g.matrixBases[g.matrixIndex]
		for index := range g.matrixCells {
			if g.matrixCells[index].Clicked(gtx) {
				g.selectedIP = base + uint32(index)
				g.hasSelected = true
				g.lastError = ""
				g.describeHost(g.selectedIP)
			}
		}
	}
	if g.sortButton.Clicked(gtx) && len(g.results) > 0 {
		if g.sortMode == sortIP {
			g.sortMode = sortLatency
		} else {
			g.sortMode = sortIP
		}
		g.sortResults()
	}
	if g.export.Clicked(gtx) && len(g.results) > 0 && !g.exporting {
		g.exportResults()
	}
	if g.openExport.Clicked(gtx) && g.lastCSV != "" {
		openInFileManager(g.lastCSV)
	}
	if g.aboutButton.Clicked(gtx) {
		g.about = true
	}
	if g.closeAbout.Clicked(gtx) {
		g.about = false
	}
	if g.scanning {
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(250 * time.Millisecond)})
	}
}

func (g *gui) applyUpdate(event ScanUpdate) {
	if event.Err != nil {
		g.scanning = false
		g.cancel = nil
		g.lastError = event.Err.Error()
		return
	}
	g.total = event.Total
	g.progress = event.Progress
	if event.Result != nil {
		result := *event.Result
		g.results = append(g.results, result)
		if address, err := netip.ParseAddr(result.IP); err == nil {
			g.resultLookup[ipv4Value(address)] = result
		}
		if g.matchesFilter(result) {
			g.visible = append(g.visible, len(g.results)-1)
		}
	}
	if event.Done {
		g.scanning = false
		g.cancel = nil
		g.finished = time.Now()
		g.sortResults()
		if event.Canceled {
			g.message = fmt.Sprintf("扫描已停止，保留 %d 条已完成的探测结果", len(g.results))
		} else {
			g.message = fmt.Sprintf("扫描完成，发现 %d 台在线主机", g.aliveCount())
		}
	}
}

func (g *gui) startScan() {
	timeout, err := strconv.Atoi(strings.TrimSpace(g.timeout.Text()))
	if err != nil {
		g.lastError = "超时时间请输入整数毫秒数"
		return
	}
	concurrency, err := strconv.Atoi(strings.TrimSpace(g.concurrency.Text()))
	if err != nil {
		g.lastError = "并发数请输入整数"
		return
	}
	config := ScanConfig{Targets: strings.TrimSpace(g.targets.Text()), Timeout: time.Duration(timeout) * time.Millisecond, Concurrency: concurrency}
	if err := validateConfig(config); err != nil {
		g.lastError = err.Error()
		return
	}
	ranges, total, _ := parseTargets(config.Targets)
	g.matrixRanges = ranges
	g.matrixBases = subnetBases(ranges)
	g.matrixIndex = 0
	g.hasSelected = false
	g.resultLookup = make(map[uint32]PingResult, total)
	ctx, cancel := context.WithCancel(context.Background())
	g.cancel = cancel
	g.scanning = true
	g.started = time.Now()
	g.finished = time.Time{}
	g.total = total
	g.progress = 0
	g.results = g.results[:0]
	g.visible = g.visible[:0]
	g.filter = filterAll
	g.sortMode = sortIP
	g.message = "正在探测目标主机…"
	g.lastError = ""
	g.lastCSV = ""
	g.view = viewMatrix
	updates := Scan(ctx, config)
	go func() {
		for event := range updates {
			g.incoming <- event
			g.window.Invalidate()
		}
	}()
}

func (g *gui) stopScan() {
	if g.cancel != nil {
		g.cancel()
		g.message = "正在停止扫描…"
	}
}

func (g *gui) setMatrixTargets(input string) {
	ranges, _, err := parseTargets(input)
	if err != nil {
		g.matrixRanges = nil
		g.matrixBases = nil
		g.matrixIndex = 0
		return
	}
	g.matrixRanges = ranges
	g.matrixBases = subnetBases(ranges)
	g.matrixIndex = 0
	g.hasSelected = false
}

// subnetBases 将任意扫描范围展开为 /24 矩阵页，单个 /16 最多产生 256 页。
func subnetBases(ranges []addressRange) []uint32 {
	seen := make(map[uint32]bool)
	bases := make([]uint32, 0)
	for _, bounds := range ranges {
		for value := uint64(bounds.start & 0xffffff00); value <= uint64(bounds.end); value += 256 {
			base := uint32(value)
			if !seen[base] {
				seen[base] = true
				bases = append(bases, base)
			}
			if value+256 > uint64(^uint32(0)) {
				break
			}
		}
	}
	return bases
}

func (g *gui) matrixContains(address uint32) bool {
	for _, bounds := range g.matrixRanges {
		if address >= bounds.start && address <= bounds.end {
			return true
		}
	}
	return false
}

func classifyHost(result PingResult, found, target bool) hostVisual {
	if !target {
		return hostExcluded
	}
	if !found {
		return hostPending
	}
	if !result.Alive {
		return hostDown
	}
	if result.Latency <= 50*time.Millisecond {
		return hostFast
	}
	if result.Latency <= 100*time.Millisecond {
		return hostMedium
	}
	return hostSlow
}

func ipv4String(value uint32) string {
	return netip.AddrFrom4([4]byte{byte(value >> 24), byte(value >> 16), byte(value >> 8), byte(value)}).String()
}

func (g *gui) describeHost(address uint32) {
	ip := ipv4String(address)
	if !g.matrixContains(address) {
		g.message = ip + " · 不在当前扫描范围内"
		return
	}
	result, found := g.resultLookup[address]
	if !found {
		if g.scanning {
			g.message = ip + " · 等待探测"
		} else {
			g.message = ip + " · 尚未扫描"
		}
		return
	}
	if result.Alive {
		g.message = ip + " · 在线 · 响应 " + formatLatency(result.Latency)
		return
	}
	note := result.Error
	if note == "" {
		note = "未收到响应"
	}
	g.message = ip + " · 不可达 · " + note
}

func (g *gui) aliveCount() int {
	count := 0
	for _, result := range g.results {
		if result.Alive {
			count++
		}
	}
	return count
}

func (g *gui) averageLatency() time.Duration {
	var total time.Duration
	count := 0
	for _, result := range g.results {
		if result.Alive {
			total += result.Latency
			count++
		}
	}
	if count == 0 {
		return 0
	}
	return total / time.Duration(count)
}

func (g *gui) matchesFilter(result PingResult) bool {
	return g.filter == filterAll || (g.filter == filterAlive && result.Alive) || (g.filter == filterDown && !result.Alive)
}

func (g *gui) rebuildVisible() {
	g.visible = g.visible[:0]
	for index, result := range g.results {
		if g.matchesFilter(result) {
			g.visible = append(g.visible, index)
		}
	}
}

func (g *gui) sortResults() {
	sort.SliceStable(g.results, func(i, j int) bool {
		if g.sortMode == sortLatency {
			if g.results[i].Alive != g.results[j].Alive {
				return g.results[i].Alive
			}
			if g.results[i].Alive && g.results[j].Alive && g.results[i].Latency != g.results[j].Latency {
				return g.results[i].Latency < g.results[j].Latency
			}
		}
		left, _ := netip.ParseAddr(g.results[i].IP)
		right, _ := netip.ParseAddr(g.results[j].IP)
		return left.Less(right)
	})
	g.rebuildVisible()
}

func (g *gui) exportResults() {
	home, err := os.UserHomeDir()
	if err != nil {
		g.lastError = "无法定位用户目录：" + err.Error()
		return
	}
	directory := filepath.Join(home, "Documents", "GoPing")
	path := filepath.Join(directory, "GoPing_"+time.Now().Format("20060102_150405")+".csv")
	snapshot := append([]PingResult(nil), g.results...)
	g.exporting = true
	g.message = "正在导出 CSV…"
	go func() {
		err := saveCSV(path, snapshot)
		g.exports <- exportResult{path: path, err: err}
		g.window.Invalidate()
	}()
}

func openInFileManager(path string) {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		command = exec.Command("explorer.exe", "/select,"+path)
	case "darwin":
		command = exec.Command("open", "-R", path)
	default:
		command = exec.Command("xdg-open", filepath.Dir(path))
	}
	_ = command.Start()
}

func (g *gui) layout(gtx layout.Context) layout.Dimensions {
	paint.Fill(gtx.Ops, colorBackground)
	return layout.Stack{}.Layout(gtx,
		layout.Expanded(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 16, Bottom: 14, Left: 16, Right: 16}.Layout(gtx, g.layoutContent)
		}),
		layout.Expanded(func(gtx layout.Context) layout.Dimensions {
			if !g.about {
				return layout.Dimensions{Size: gtx.Constraints.Max}
			}
			return g.layoutAbout(gtx)
		}),
	)
}

func (g *gui) layoutSidebar(gtx layout.Context) layout.Dimensions {
	return surface(gtx, colorSidebar, colorBorder, 0, func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Top: 22, Bottom: 18, Left: 16, Right: 16}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx layout.Context) layout.Dimensions { return logoMark(gtx, 34) }),
						layout.Rigid(layout.Spacer{Width: 10}.Layout),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							label := material.Label(g.theme, 24, "GoPing")
							label.Font.Weight = font.Bold
							label.Color = colorInk
							return label.Layout(gtx)
						}),
					)
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Inset{Top: 5, Bottom: 28, Left: 44}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						return mutedLabel(gtx, g.theme, 10, "NETWORK DISCOVERY")
					})
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Inset{Bottom: 12}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						return mutedLabel(gtx, g.theme, 11, "工作空间")
					})
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return surface(gtx, colorPrimaryBg, colorPrimaryBg, 8, func(gtx layout.Context) layout.Dimensions {
						return layout.Inset{Top: 12, Bottom: 12, Left: 12, Right: 8}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
								layout.Rigid(func(gtx layout.Context) layout.Dimensions { return statusDot(gtx, colorPrimary, 8) }),
								layout.Rigid(layout.Spacer{Width: 10}.Layout),
								layout.Rigid(func(gtx layout.Context) layout.Dimensions {
									label := material.Label(g.theme, 14, "主机发现")
									label.Color = colorPrimary
									label.Font.Weight = font.SemiBold
									return label.Layout(gtx)
								}),
							)
						})
					})
				}),
				layout.Rigid(layout.Spacer{Height: 8}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return g.aboutButton.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						return layout.Inset{Top: 12, Bottom: 12, Left: 12, Right: 8}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
								layout.Rigid(func(gtx layout.Context) layout.Dimensions { return statusDot(gtx, colorMuted, 8) }),
								layout.Rigid(layout.Spacer{Width: 10}.Layout),
								layout.Rigid(func(gtx layout.Context) layout.Dimensions { return mutedLabel(gtx, g.theme, 14, "使用指南") }),
							)
						})
					})
				}),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					return layout.Dimensions{Size: image.Pt(1, gtx.Constraints.Min.Y)}
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return surface(gtx, colorSurface, colorBorder, 10, func(gtx layout.Context) layout.Dimensions {
						return layout.UniformInset(13).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
								layout.Rigid(func(gtx layout.Context) layout.Dimensions {
									label := material.Label(g.theme, 13, "轻量，也足够可靠")
									label.Font.Weight = font.SemiBold
									return label.Layout(gtx)
								}),
								layout.Rigid(layout.Spacer{Height: 7}.Layout),
								layout.Rigid(func(gtx layout.Context) layout.Dimensions {
									label := material.Label(g.theme, 11, "本地执行 · 无数据上传\n支持 CIDR 与实时结果")
									label.Color = colorMuted
									return label.Layout(gtx)
								}),
							)
						})
					})
				}),
				layout.Rigid(layout.Spacer{Height: 18}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx layout.Context) layout.Dimensions { return statusDot(gtx, colorGreen, 6) }),
						layout.Rigid(layout.Spacer{Width: 7}.Layout),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return mutedLabel(gtx, g.theme, 10, "本地引擎已就绪  ·  v2.0")
						}),
					)
				}),
			)
		})
	})
}

func (g *gui) layoutContent(gtx layout.Context) layout.Dimensions {
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(g.layoutHeader),
		layout.Rigid(layout.Spacer{Height: 12}.Layout),
		layout.Rigid(g.layoutConfig),
		layout.Rigid(layout.Spacer{Height: 10}.Layout),
		layout.Rigid(g.layoutStats),
		layout.Rigid(layout.Spacer{Height: 10}.Layout),
		layout.Flexed(1, g.layoutResults),
	)
}

func (g *gui) layoutHeader(gtx layout.Context) layout.Dimensions {
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return logoMark(gtx, 30) }),
		layout.Rigid(layout.Spacer{Width: 9}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			label := material.Label(g.theme, 20, "GoPing")
			label.Font.Weight = font.Bold
			label.Color = colorInk
			return label.Layout(gtx)
		}),
		layout.Rigid(layout.Spacer{Width: 10}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return mutedLabel(gtx, g.theme, 11, "主机发现")
		}),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return layout.Dimensions{Size: image.Pt(gtx.Constraints.Min.X, 1)}
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return pill(gtx, g.theme, "IPv4  ·  ICMP", colorPrimaryBg, colorPrimary)
		}),
		layout.Rigid(layout.Spacer{Width: 12}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return g.aboutButton.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return mutedLabel(gtx, g.theme, 11, "使用指南")
			})
		}),
	)
}

func (g *gui) layoutConfig(gtx layout.Context) layout.Dimensions {
	return surface(gtx, colorSurface, colorBorder, 12, func(gtx layout.Context) layout.Dimensions {
		return layout.UniformInset(12).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							gtx.Constraints.Min.X = gtx.Dp(34)
							return mutedLabel(gtx, g.theme, 11, "目标")
						}),
						layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
							return inputField(gtx, g.theme, &g.targets, "IPv4 / CIDR，例如 192.168.1.0/24", g.scanning)
						}),
						layout.Rigid(layout.Spacer{Width: 10}.Layout),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return g.detect.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
								label := material.Label(g.theme, 11, "本机网段")
								label.Color = colorPrimary
								return label.Layout(gtx)
							})
						}),
						layout.Rigid(layout.Spacer{Width: 12}.Layout),
						layout.Rigid(g.layoutStartButton),
					)
				}),
				layout.Rigid(layout.Spacer{Height: 10}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return g.compactInput(gtx, "超时(ms)", &g.timeout, 76)
						}),
						layout.Rigid(layout.Spacer{Width: 12}.Layout),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return g.compactInput(gtx, "并发", &g.concurrency, 64)
						}),
						layout.Rigid(layout.Spacer{Width: 16}.Layout),
						layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
							return mutedLabel(gtx, g.theme, 9, "支持多目标，逗号或空格分隔")
						}),
					)
				}),
			)
		})
	})
}

func (g *gui) compactInput(gtx layout.Context, title string, editor *widget.Editor, width unit.Dp) layout.Dimensions {
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return mutedLabel(gtx, g.theme, 10, title) }),
		layout.Rigid(layout.Spacer{Width: 6}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.X = gtx.Dp(width)
			gtx.Constraints.Max.X = gtx.Dp(width)
			return inputField(gtx, g.theme, editor, "", g.scanning)
		}),
	)
}

func (g *gui) layoutStartButton(gtx layout.Context) layout.Dimensions {
	caption := "开始  →"
	background := colorPrimary
	if g.scanning {
		caption = "停止  ■"
		background = colorRed
	}
	button := material.Button(g.theme, &g.start, caption)
	button.Background = background
	button.Color = colorSurface
	button.CornerRadius = 8
	button.TextSize = 14
	button.Font.Weight = font.SemiBold
	button.Inset = layout.Inset{Top: 9, Bottom: 9, Left: 16, Right: 16}
	return button.Layout(gtx)
}

func (g *gui) layoutStats(gtx layout.Context) layout.Dimensions {
	alive := g.aliveCount()
	elapsed := time.Duration(0)
	if !g.started.IsZero() {
		end := g.finished
		if g.scanning {
			end = time.Now()
		}
		elapsed = end.Sub(g.started)
	}
	progress := fmt.Sprintf("%d/%d", g.progress, g.total)
	avg := "—"
	if alive > 0 {
		avg = formatLatency(g.averageLatency())
	}
	duration := "0.0 s"
	if !g.started.IsZero() {
		duration = formatDuration(elapsed)
	}
	return surface(gtx, colorSurface, colorBorder, 10, func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Top: 9, Bottom: 9, Left: 14, Right: 14}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					return compactStat(gtx, g.theme, "已探测", progress, colorPrimary)
				}),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					return compactStat(gtx, g.theme, "在线", strconv.Itoa(alive), colorGreen)
				}),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					return compactStat(gtx, g.theme, "平均", avg, colorAmber)
				}),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					return compactStat(gtx, g.theme, "用时", duration, colorMuted)
				}),
			)
		})
	})
}

func compactStat(gtx layout.Context, theme *material.Theme, title, value string, accent color.NRGBA) layout.Dimensions {
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return statusDot(gtx, accent, 5) }),
		layout.Rigid(layout.Spacer{Width: 6}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return mutedLabel(gtx, theme, 10, title) }),
		layout.Rigid(layout.Spacer{Width: 7}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			label := material.Label(theme, 12, value)
			label.Font.Weight = font.SemiBold
			label.Color = colorInk
			label.MaxLines = 1
			return label.Layout(gtx)
		}),
	)
}

func statCard(gtx layout.Context, theme *material.Theme, title, value, subtitle string, accent color.NRGBA) layout.Dimensions {
	gtx.Constraints.Min.Y = gtx.Dp(76)
	return surface(gtx, colorSurface, colorBorder, 12, func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Top: 10, Bottom: 9, Left: 14, Right: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx layout.Context) layout.Dimensions { return statusDot(gtx, accent, 5) }),
						layout.Rigid(layout.Spacer{Width: 7}.Layout),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions { return mutedLabel(gtx, theme, 11, title) }),
					)
				}),
				layout.Rigid(layout.Spacer{Height: 4}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					label := material.Label(theme, 20, value)
					label.Font.Weight = font.SemiBold
					label.Color = colorInk
					label.MaxLines = 1
					return label.Layout(gtx)
				}),
				layout.Rigid(layout.Spacer{Height: 1}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions { return mutedLabel(gtx, theme, 9, subtitle) }),
			)
		})
	})
}

func (g *gui) layoutResults(gtx layout.Context) layout.Dimensions {
	return surface(gtx, colorSurface, colorBorder, 12, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Top: 10, Bottom: 10, Left: 18, Right: 16}.Layout(gtx, g.layoutResultToolbar)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return horizontalRule(gtx, colorBorder) }),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if g.view == viewMatrix {
					return g.layoutMatrixHeader(gtx)
				}
				return g.layoutTableHeader(gtx)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return horizontalRule(gtx, colorBorder) }),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				if g.view == viewMatrix {
					return g.layoutMatrix(gtx)
				}
				return g.layoutTableBody(gtx)
			}),
			layout.Rigid(g.layoutStatusBar),
		)
	})
}

func (g *gui) layoutResultToolbar(gtx layout.Context) layout.Dimensions {
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			title := "主机矩阵"
			if g.view == viewList {
				title = "扫描结果"
			}
			label := material.Label(g.theme, 14, title)
			label.Font.Weight = font.SemiBold
			return label.Layout(gtx)
		}),
		layout.Rigid(layout.Spacer{Width: 12}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return g.viewButton(gtx, 0, "矩阵") }),
		layout.Rigid(layout.Spacer{Width: 4}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return g.viewButton(gtx, 1, "列表") }),
		layout.Rigid(layout.Spacer{Width: 14}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			if g.view == viewMatrix {
				return layout.Dimensions{}
			}
			return g.filterButton(gtx, 0, "全部")
		}),
		layout.Rigid(layout.Spacer{Width: 4}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			if g.view == viewMatrix {
				return layout.Dimensions{}
			}
			return g.filterButton(gtx, 1, "在线")
		}),
		layout.Rigid(layout.Spacer{Width: 4}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			if g.view == viewMatrix {
				return layout.Dimensions{}
			}
			return g.filterButton(gtx, 2, "不可达")
		}),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return layout.Dimensions{Size: image.Pt(gtx.Constraints.Min.X, 1)}
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			if g.view == viewMatrix {
				return layout.Dimensions{}
			}
			caption := "IP 排序"
			if g.sortMode == sortIP {
				caption = "响应排序"
			}
			button := material.Button(g.theme, &g.sortButton, caption)
			button.Color = colorMuted
			button.Background = colorSurface
			button.TextSize = 11
			button.Inset = layout.Inset{Top: 7, Bottom: 7, Left: 8, Right: 8}
			return button.Layout(gtx)
		}),
		layout.Rigid(layout.Spacer{Width: 8}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			caption := "导出 CSV  ↓"
			if g.exporting {
				caption = "导出中…"
			}
			button := material.Button(g.theme, &g.export, caption)
			button.Background = colorPrimaryBg
			button.Color = colorPrimary
			button.TextSize = 11
			button.CornerRadius = 6
			button.Inset = layout.Inset{Top: 7, Bottom: 7, Left: 10, Right: 10}
			return button.Layout(gtx)
		}),
	)
}

func (g *gui) viewButton(gtx layout.Context, index int, caption string) layout.Dimensions {
	background, foreground := colorSurface, colorMuted
	if g.view == resultView(index) {
		background, foreground = colorInk, colorSurface
	}
	return g.views[index].Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return surface(gtx, background, background, 6, func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 6, Bottom: 6, Left: 10, Right: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				label := material.Label(g.theme, 11, caption)
				label.Color = foreground
				return label.Layout(gtx)
			})
		})
	})
}

func (g *gui) filterButton(gtx layout.Context, index int, caption string) layout.Dimensions {
	background, foreground := colorSurface, colorMuted
	if g.filter == resultFilter(index) {
		background, foreground = colorPrimaryBg, colorPrimary
	}
	return g.filters[index].Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return surface(gtx, background, background, 6, func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 6, Bottom: 6, Left: 9, Right: 9}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				label := material.Label(g.theme, 11, caption)
				label.Color = foreground
				return label.Layout(gtx)
			})
		})
	})
}

func (g *gui) layoutMatrixHeader(gtx layout.Context) layout.Dimensions {
	return layout.Inset{Top: 9, Bottom: 9, Left: 16, Right: 16}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				button := material.Button(g.theme, &g.previousNet, "‹")
				button.Background = colorPrimaryBg
				button.Color = colorPrimary
				button.CornerRadius = 6
				button.Inset = layout.Inset{Top: 4, Bottom: 4, Left: 11, Right: 11}
				return button.Layout(gtx)
			}),
			layout.Rigid(layout.Spacer{Width: 8}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				caption := "无有效网段"
				if len(g.matrixBases) > 0 {
					caption = ipv4String(g.matrixBases[g.matrixIndex]) + "/24"
				}
				label := material.Label(g.theme, 13, caption)
				label.Font.Weight = font.SemiBold
				label.Color = colorInk
				return label.Layout(gtx)
			}),
			layout.Rigid(layout.Spacer{Width: 8}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				button := material.Button(g.theme, &g.nextNet, "›")
				button.Background = colorPrimaryBg
				button.Color = colorPrimary
				button.CornerRadius = 6
				button.Inset = layout.Inset{Top: 4, Bottom: 4, Left: 11, Right: 11}
				return button.Layout(gtx)
			}),
			layout.Rigid(layout.Spacer{Width: 10}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return mutedLabel(gtx, g.theme, 10, fmt.Sprintf("%d / %d", minInt(g.matrixIndex+1, len(g.matrixBases)), len(g.matrixBases)))
			}),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return layout.Dimensions{Size: image.Pt(gtx.Constraints.Min.X, 1)}
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return matrixLegend(gtx, g.theme, "< 50 ms", hostFast) }),
			layout.Rigid(layout.Spacer{Width: 10}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return matrixLegend(gtx, g.theme, "50–100 ms", hostMedium)
			}),
			layout.Rigid(layout.Spacer{Width: 10}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return matrixLegend(gtx, g.theme, "> 100 ms", hostSlow) }),
			layout.Rigid(layout.Spacer{Width: 10}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return matrixLegend(gtx, g.theme, "不响应", hostDown) }),
		)
	})
}

func minInt(left, right int) int {
	if left < right {
		return left
	}
	return right
}

func matrixLegend(gtx layout.Context, theme *material.Theme, caption string, visual hostVisual) layout.Dimensions {
	background, _, _ := matrixPalette(visual)
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return statusDot(gtx, background, 7) }),
		layout.Rigid(layout.Spacer{Width: 5}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return mutedLabel(gtx, theme, 9, caption) }),
	)
}

func matrixPalette(visual hostVisual) (color.NRGBA, color.NRGBA, color.NRGBA) {
	switch visual {
	case hostFast:
		return color.NRGBA{R: 48, G: 177, B: 128, A: 255}, colorSurface, color.NRGBA{R: 48, G: 177, B: 128, A: 255}
	case hostMedium:
		return color.NRGBA{R: 244, G: 194, B: 82, A: 255}, colorInk, color.NRGBA{R: 244, G: 194, B: 82, A: 255}
	case hostSlow:
		return color.NRGBA{R: 239, G: 155, B: 73, A: 255}, colorInk, color.NRGBA{R: 239, G: 155, B: 73, A: 255}
	case hostDown:
		return color.NRGBA{R: 224, G: 82, B: 94, A: 255}, colorSurface, color.NRGBA{R: 224, G: 82, B: 94, A: 255}
	case hostExcluded:
		return color.NRGBA{R: 250, G: 251, B: 253, A: 255}, color.NRGBA{R: 195, G: 202, B: 213, A: 255}, colorBorder
	default:
		return color.NRGBA{R: 241, G: 244, B: 249, A: 255}, color.NRGBA{R: 142, G: 153, B: 171, A: 255}, colorSurface
	}
}

func (g *gui) layoutMatrix(gtx layout.Context) layout.Dimensions {
	if len(g.matrixBases) == 0 {
		return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return mutedLabel(gtx, g.theme, 12, "请输入有效的 IPv4 地址或 CIDR 网段以生成矩阵")
		})
	}
	return layout.Inset{Top: 8, Bottom: 8, Left: 14, Right: 14}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		cellHeight := gtx.Constraints.Max.Y / 16
		if cellHeight < 14 {
			cellHeight = 14
		}
		base := g.matrixBases[g.matrixIndex]
		list := material.List(g.theme, &g.matrixList)
		list.AnchorStrategy = material.Overlay
		return list.Layout(gtx, 16, func(gtx layout.Context, row int) layout.Dimensions {
			return layout.Flex{Axis: layout.Horizontal}.Layout(gtx,
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return g.matrixCell(gtx, base, row*16+0, cellHeight) }),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return g.matrixCell(gtx, base, row*16+1, cellHeight) }),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return g.matrixCell(gtx, base, row*16+2, cellHeight) }),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return g.matrixCell(gtx, base, row*16+3, cellHeight) }),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return g.matrixCell(gtx, base, row*16+4, cellHeight) }),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return g.matrixCell(gtx, base, row*16+5, cellHeight) }),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return g.matrixCell(gtx, base, row*16+6, cellHeight) }),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return g.matrixCell(gtx, base, row*16+7, cellHeight) }),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return g.matrixCell(gtx, base, row*16+8, cellHeight) }),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return g.matrixCell(gtx, base, row*16+9, cellHeight) }),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return g.matrixCell(gtx, base, row*16+10, cellHeight) }),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return g.matrixCell(gtx, base, row*16+11, cellHeight) }),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return g.matrixCell(gtx, base, row*16+12, cellHeight) }),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return g.matrixCell(gtx, base, row*16+13, cellHeight) }),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return g.matrixCell(gtx, base, row*16+14, cellHeight) }),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return g.matrixCell(gtx, base, row*16+15, cellHeight) }),
			)
		})
	})
}

func (g *gui) matrixCell(gtx layout.Context, base uint32, index, cellHeight int) layout.Dimensions {
	address := base + uint32(index)
	result, found := g.resultLookup[address]
	visual := classifyHost(result, found, g.matrixContains(address))
	background, foreground, border := matrixPalette(visual)
	if g.hasSelected && g.selectedIP == address {
		border = colorPrimary
	}
	return g.matrixCells[index].Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		gtx.Constraints.Min.Y = cellHeight
		gtx.Constraints.Max.Y = cellHeight
		return layout.UniformInset(1).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return surface(gtx, background, border, 4, func(gtx layout.Context) layout.Dimensions {
				return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					label := material.Label(g.theme, 10, strconv.Itoa(index))
					label.Color = foreground
					label.Font.Weight = font.Medium
					label.MaxLines = 1
					return label.Layout(gtx)
				})
			})
		})
	})
}

func (g *gui) layoutTableHeader(gtx layout.Context) layout.Dimensions {
	return layout.Inset{Top: 10, Bottom: 10, Left: 18, Right: 18}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Horizontal}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.X = gtx.Dp(80)
				return mutedLabel(gtx, g.theme, 10, "状态")
			}),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return mutedLabel(gtx, g.theme, 10, "IP 地址") }),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.X = gtx.Dp(110)
				return mutedLabel(gtx, g.theme, 10, "响应时间")
			}),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return mutedLabel(gtx, g.theme, 10, "备注") }),
		)
	})
}

func (g *gui) layoutTableBody(gtx layout.Context) layout.Dimensions {
	if len(g.visible) == 0 {
		return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions { return emptyMark(gtx, 44) }),
				layout.Rigid(layout.Spacer{Height: 10}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					label := material.Label(g.theme, 14, "准备发现网络中的设备")
					label.Color = colorInk
					return label.Layout(gtx)
				}),
				layout.Rigid(layout.Spacer{Height: 5}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					caption := "填写目标网段，点击「开始扫描」"
					if len(g.results) > 0 {
						caption = "当前筛选条件下没有结果"
					}
					return mutedLabel(gtx, g.theme, 11, caption)
				}),
			)
		})
	}
	list := material.List(g.theme, &g.resultList)
	list.AnchorStrategy = material.Overlay
	return list.Layout(gtx, len(g.visible), func(gtx layout.Context, index int) layout.Dimensions {
		result := g.results[g.visible[index]]
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return g.layoutResultRow(gtx, result, index) }),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return horizontalRule(gtx, color.NRGBA{R: 240, G: 243, B: 248, A: 255})
			}),
		)
	})
}

func (g *gui) layoutResultRow(gtx layout.Context, result PingResult, index int) layout.Dimensions {
	background := colorSurface
	if index%2 == 1 {
		background = color.NRGBA{R: 252, G: 253, B: 255, A: 255}
	}
	return surface(gtx, background, background, 0, func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Top: 11, Bottom: 11, Left: 18, Right: 18}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min.X = gtx.Dp(80)
					caption, bg, fg := "不可达", colorRedBg, colorRed
					if result.Alive {
						caption, bg, fg = "在线", colorGreenBg, colorGreen
					}
					return pill(gtx, g.theme, caption, bg, fg)
				}),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					label := material.Label(g.theme, 13, result.IP)
					label.Color = colorInk
					label.Font.Weight = font.Medium
					return label.Layout(gtx)
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min.X = gtx.Dp(110)
					latency := "—"
					if result.Alive {
						latency = formatLatency(result.Latency)
					}
					label := material.Label(g.theme, 12, latency)
					label.Color = colorMuted
					if result.Alive {
						label.Color = colorGreen
					}
					return label.Layout(gtx)
				}),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					note := "主机响应正常"
					if !result.Alive {
						note = result.Error
						if note == "" {
							note = "未收到响应"
						}
					}
					label := material.Label(g.theme, 11, note)
					label.Color = colorMuted
					label.MaxLines = 1
					return label.Layout(gtx)
				}),
			)
		})
	})
}

func (g *gui) layoutStatusBar(gtx layout.Context) layout.Dimensions {
	status := "等待扫描"
	if g.scanning {
		status = fmt.Sprintf("扫描中  %d / %d", g.progress, g.total)
	} else if len(g.results) > 0 {
		status = fmt.Sprintf("已完成 %d 个目标", g.progress)
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			fraction := float32(0)
			if g.total > 0 {
				fraction = float32(g.progress) / float32(g.total)
			}
			return progressBar(gtx, fraction, g.scanning)
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 9, Bottom: 10, Left: 18, Right: 16}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions { return statusDot(gtx, colorGreen, 5) }),
					layout.Rigid(layout.Spacer{Width: 7}.Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions { return mutedLabel(gtx, g.theme, 10, status) }),
					layout.Rigid(layout.Spacer{Width: 16}.Layout),
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						caption := g.message
						if g.lastError != "" {
							caption = g.lastError
						}
						label := material.Label(g.theme, 10, caption)
						label.Color = colorMuted
						if g.lastError != "" {
							label.Color = colorRed
						}
						label.MaxLines = 1
						return label.Layout(gtx)
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						if g.lastCSV == "" {
							return layout.Dimensions{}
						}
						return g.openExport.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							label := material.Label(g.theme, 10, "打开文件  ↗")
							label.Color = colorPrimary
							return label.Layout(gtx)
						})
					}),
				)
			})
		}),
	)
}

func (g *gui) layoutAbout(gtx layout.Context) layout.Dimensions {
	return layout.Stack{}.Layout(gtx,
		layout.Expanded(func(gtx layout.Context) layout.Dimensions {
			paint.Fill(gtx.Ops, color.NRGBA{R: 24, G: 31, B: 48, A: 125})
			return layout.Dimensions{Size: gtx.Constraints.Max}
		}),
		layout.Stacked(func(gtx layout.Context) layout.Dimensions {
			return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.X = gtx.Dp(480)
				gtx.Constraints.Max.X = gtx.Dp(480)
				return surface(gtx, colorSurface, colorSurface, 16, func(gtx layout.Context) layout.Dimensions {
					return layout.UniformInset(26).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								label := material.Label(g.theme, 22, "关于 GoPing")
								label.Font.Weight = font.Bold
								return label.Layout(gtx)
							}),
							layout.Rigid(layout.Spacer{Height: 8}.Layout),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								return mutedLabel(gtx, g.theme, 12, "简单、直观的本地 IPv4 网络发现工具")
							}),
							layout.Rigid(layout.Spacer{Height: 22}.Layout),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								label := material.Label(g.theme, 13, "1. 输入单个 IP、CIDR 网段，或多个目标。\n\n2. 根据网络质量设置超时和并发，然后开始扫描。\n\n3. 筛选在线设备、按响应排序，或导出 CSV。\n\n注意：Windows 需要管理员权限发送 ICMP；部分设备会禁用 Ping，显示不可达并不一定代表设备不存在。")
								label.Color = colorInk
								return label.Layout(gtx)
							}),
							layout.Rigid(layout.Spacer{Height: 24}.Layout),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
									layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
										return layout.Dimensions{Size: image.Pt(gtx.Constraints.Min.X, 1)}
									}),
									layout.Rigid(func(gtx layout.Context) layout.Dimensions {
										button := material.Button(g.theme, &g.closeAbout, "知道了")
										button.Background = colorPrimary
										button.CornerRadius = 8
										return button.Layout(gtx)
									}),
								)
							}),
						)
					})
				})
			})
		}),
	)
}

func inputField(gtx layout.Context, theme *material.Theme, editor *widget.Editor, hint string, disabled bool) layout.Dimensions {
	editor.ReadOnly = disabled
	return surface(gtx, color.NRGBA{R: 250, G: 251, B: 253, A: 255}, colorBorder, 8, func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Top: 9, Bottom: 9, Left: 12, Right: 12}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			style := material.Editor(theme, editor, hint)
			style.TextSize = 13
			style.Color = colorInk
			style.HintColor = colorMuted
			style.SelectionColor = colorPrimaryBg
			return style.Layout(gtx)
		})
	})
}

func surface(gtx layout.Context, background, border color.NRGBA, radius unit.Dp, content layout.Widget) layout.Dimensions {
	return layout.Background{}.Layout(gtx,
		func(gtx layout.Context) layout.Dimensions {
			defer clip.UniformRRect(image.Rectangle{Max: gtx.Constraints.Min}, gtx.Dp(radius)).Push(gtx.Ops).Pop()
			paint.Fill(gtx.Ops, background)
			if border != background {
				path := clip.UniformRRect(image.Rectangle{Max: gtx.Constraints.Min}, gtx.Dp(radius)).Path(gtx.Ops)
				paint.FillShape(gtx.Ops, border, clip.Stroke{Path: path, Width: float32(gtx.Dp(1))}.Op())
			}
			return layout.Dimensions{Size: gtx.Constraints.Min}
		}, content)
}

func mutedLabel(gtx layout.Context, theme *material.Theme, size unit.Sp, value string) layout.Dimensions {
	label := material.Label(theme, size, value)
	label.Color = colorMuted
	return label.Layout(gtx)
}

func pill(gtx layout.Context, theme *material.Theme, caption string, background, foreground color.NRGBA) layout.Dimensions {
	return surface(gtx, background, background, 10, func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Top: 4, Bottom: 4, Left: 9, Right: 9}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			label := material.Label(theme, 10, caption)
			label.Color = foreground
			label.Font.Weight = font.Medium
			return label.Layout(gtx)
		})
	})
}

func statusDot(gtx layout.Context, value color.NRGBA, diameter unit.Dp) layout.Dimensions {
	size := gtx.Dp(diameter)
	defer clip.Ellipse(image.Rectangle{Max: image.Pt(size, size)}).Push(gtx.Ops).Pop()
	paint.Fill(gtx.Ops, value)
	return layout.Dimensions{Size: image.Pt(size, size)}
}

func horizontalRule(gtx layout.Context, value color.NRGBA) layout.Dimensions {
	height := gtx.Dp(1)
	defer clip.Rect(image.Rectangle{Max: image.Pt(gtx.Constraints.Max.X, height)}).Push(gtx.Ops).Pop()
	paint.Fill(gtx.Ops, value)
	return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, height)}
}

func progressBar(gtx layout.Context, fraction float32, active bool) layout.Dimensions {
	width := gtx.Constraints.Max.X
	height := gtx.Dp(3)
	defer clip.Rect(image.Rectangle{Max: image.Pt(width, height)}).Push(gtx.Ops).Pop()
	paint.Fill(gtx.Ops, colorBorder)
	if fraction > 0 {
		if fraction > 1 {
			fraction = 1
		}
		defer clip.Rect(image.Rectangle{Max: image.Pt(int(float32(width)*fraction), height)}).Push(gtx.Ops).Pop()
		paint.Fill(gtx.Ops, colorPrimary)
	} else if active {
		defer clip.Rect(image.Rectangle{Max: image.Pt(gtx.Dp(30), height)}).Push(gtx.Ops).Pop()
		paint.Fill(gtx.Ops, colorPrimary)
	}
	return layout.Dimensions{Size: image.Pt(width, height)}
}

func logoMark(gtx layout.Context, size unit.Dp) layout.Dimensions {
	pixels := gtx.Dp(size)
	defer clip.UniformRRect(image.Rectangle{Max: image.Pt(pixels, pixels)}, gtx.Dp(10)).Push(gtx.Ops).Pop()
	paint.Fill(gtx.Ops, colorPrimary)
	center := pixels / 2
	drawCircle := func(x, y, radius int, c color.NRGBA) {
		defer clip.Ellipse(image.Rect(x-radius, y-radius, x+radius, y+radius)).Push(gtx.Ops).Pop()
		paint.Fill(gtx.Ops, c)
	}
	drawRing := func(radius int) {
		path := clip.Ellipse(image.Rect(center-radius, center-radius, center+radius, center+radius)).Path(gtx.Ops)
		paint.FillShape(gtx.Ops, colorSurface, clip.Stroke{Path: path, Width: float32(maxInt(1, pixels/17))}.Op())
	}
	drawRing(pixels * 11 / 34)
	drawRing(pixels * 7 / 34)
	drawCircle(center, center, maxInt(2, pixels/11), colorSurface)
	drawCircle(pixels*26/34, pixels*9/34, maxInt(3, pixels/7), colorSurface)
	drawCircle(pixels*26/34, pixels*9/34, maxInt(2, pixels/10), color.NRGBA{R: 89, G: 216, B: 163, A: 255})
	return layout.Dimensions{Size: image.Pt(pixels, pixels)}
}

func maxInt(left, right int) int {
	if left > right {
		return left
	}
	return right
}

func emptyMark(gtx layout.Context, size unit.Dp) layout.Dimensions {
	pixels := gtx.Dp(size)
	defer clip.Ellipse(image.Rectangle{Max: image.Pt(pixels, pixels)}).Push(gtx.Ops).Pop()
	paint.Fill(gtx.Ops, colorPrimaryBg)
	inner := pixels / 2
	radius := pixels / 9
	defer clip.Ellipse(image.Rect(inner-radius, inner-radius, inner+radius, inner+radius)).Push(gtx.Ops).Pop()
	paint.Fill(gtx.Ops, colorPrimary)
	return layout.Dimensions{Size: image.Pt(pixels, pixels)}
}
