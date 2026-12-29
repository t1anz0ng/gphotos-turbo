package push

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/lucasb-eyer/go-colorful"
)

// TUI event messages emitted by the upload worker pool.
type (
	tuiPhaseMsg struct {
		phase  string // "scanning", "uploading", "done"
		folder string
	}
	tuiScanProgressMsg struct {
		scanned int
		queued  int
		skipped int
	}
	tuiScanDoneMsg struct {
		total   int
		skipped int
		folder  string
	}
	tuiUploadedMsg struct {
		count int
		bytes int64
		file  string
	}
	tuiBatchMsg struct {
		count int
		album string
		last  string
	}
	tuiRetryMsg struct {
		file   string
		reason string
		wait   time.Duration
	}
	tuiErrorMsg struct {
		file string
		err  string
	}
	tuiWarnMsg struct {
		msg string
	}
	tuiDoneMsg struct {
		err error
	}
	tuiTickMsg time.Time
)

type logLevel int

const (
	logInfo logLevel = iota
	logSuccess
	logRetry
	logWarn
	logError
)

type logEntry struct {
	ts    string
	level logLevel
	text  string
}

type tuiModel struct {
	account     string
	source      string
	concurrency int
	batchSize   int
	dryRun      bool

	scanning    bool
	scanChecked int
	scanQueued  int
	scanSkipped int

	total       int
	uploaded    int
	failed      int
	retries     int
	bytesTotal  int64
	lastFile    string
	startTime   time.Time
	uploadStart time.Time
	lastSample  time.Time
	smoothRate  float64 // files/min EMA
	smoothMBps  float64 // MB/s EMA
	cachedETA   string
	finished    bool
	cancelled   bool
	finalErr    error
	cancelFunc  func()

	logs []logEntry

	spinner spinner.Model
	width   int
	height  int
}

// Material Design 3 dark-theme palette (Google tonal 300/500 colors for dark surfaces).
var (
	colorPrimary   = lipgloss.Color("#8AB4F8") // Material Blue 300
	colorPrimaryBg = lipgloss.Color("#4285F4") // Google Blue 500
	colorSuccess   = lipgloss.Color("#81C995") // Material Green 300
	colorWarn      = lipgloss.Color("#FDD663") // Material Yellow 300
	colorError     = lipgloss.Color("#F28B82") // Material Red 300
	colorCyan      = lipgloss.Color("#78D9EC") // Material Cyan 300
	colorPurple    = lipgloss.Color("#C58AF9") // Material Purple 300
	colorMuted     = lipgloss.Color("#9AA0A6") // Material Gray 500
	colorSurface   = lipgloss.Color("#5F6368") // Material Gray 700
	colorBorder    = lipgloss.Color("#3C4043") // Material Outline Dark
	colorTrack     = lipgloss.Color("#303134") // Material Surface Variant

	titleBadgeStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(colorPrimaryBg).
			Padding(0, 1)

	dryRunBadgeStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#202124")).
				Background(colorWarn).
				Padding(0, 1)

	scanBadgeStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#202124")).
			Background(colorCyan).
			Padding(0, 1)

	cardStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorBorder).
			Padding(0, 1)

	sectionLabelStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorSurface)

	statLabelStyle = lipgloss.NewStyle().
			Foreground(colorMuted)

	mutedStyle = lipgloss.NewStyle().Foreground(colorMuted)
)

const maxStoredLogs = 200

func newTUIModel(account, source string, concurrency, batchSize int, dryRun bool, cancelFunc func()) tuiModel {
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(colorPrimary)

	return tuiModel{
		account:     account,
		source:      source,
		concurrency: concurrency,
		batchSize:   batchSize,
		dryRun:      dryRun,
		scanning:    true,
		startTime:   time.Now(),
		uploadStart: time.Now(),
		cancelFunc:  cancelFunc,
		spinner:     sp,
		width:       80,
		height:      24,
	}
}

func (m tuiModel) Init() tea.Cmd {
	return tea.Batch(m.spinner.Tick, tuiTick())
}

func tuiTick() tea.Cmd {
	return tea.Tick(500*time.Millisecond, func(t time.Time) tea.Msg {
		return tuiTickMsg(t)
	})
}

func (m *tuiModel) boxWidth() int {
	w := m.width - 2
	if w < 24 {
		w = 24
	}
	return w
}

func (m *tuiModel) innerWidth() int {
	w := m.boxWidth() - 4 // border (2) + horizontal padding (2)
	if w < 16 {
		w = 16
	}
	return w
}

func (m tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c", "q":
			if !m.finished {
				m.cancelled = true
				m.addLog(logWarn, "Cancelling uploads...")
				if m.cancelFunc != nil {
					m.cancelFunc()
				}
			}
			return m, tea.Quit
		}

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case tuiTickMsg:
		if m.finished {
			return m, nil
		}
		return m, tuiTick()

	case tuiPhaseMsg:
		if msg.phase == "scanning" {
			m.scanning = true
		}
		if msg.folder != "" {
			m.source = msg.folder
		}
		return m, nil

	case tuiScanProgressMsg:
		m.scanChecked = msg.scanned
		m.scanQueued = msg.queued
		m.scanSkipped = msg.skipped
		return m, nil

	case tuiScanDoneMsg:
		m.scanning = false
		m.total = msg.total
		m.scanQueued = msg.total
		m.scanSkipped = msg.skipped
		m.uploadStart = time.Now()
		m.lastSample = time.Time{}
		m.smoothRate = 0
		m.smoothMBps = 0
		m.cachedETA = ""
		if msg.folder != "" {
			m.source = msg.folder
		}
		if msg.skipped > 0 {
			m.addLog(logInfo, fmt.Sprintf("Scan complete: %d to upload (%d already uploaded skipped)", msg.total, msg.skipped))
		} else {
			m.addLog(logInfo, fmt.Sprintf("Scan complete: %d to upload", msg.total))
		}
		return m, nil

	case tuiUploadedMsg:
		m.uploaded += msg.count
		m.bytesTotal += msg.bytes
		if msg.file != "" {
			m.lastFile = msg.file
		}
		return m, nil

	case tuiBatchMsg:
		label := "main library"
		if msg.album != "" {
			label = msg.album
		}
		if msg.last != "" {
			m.lastFile = msg.last
		}
		m.addLog(logSuccess, fmt.Sprintf("Committed batch of %d → %s", msg.count, label))
		m.updateSmoothedMetrics()
		return m, nil

	case tuiRetryMsg:
		m.retries++
		m.addLog(logRetry, fmt.Sprintf("Retry (%s) in %s: %s", msg.reason, msg.wait, filepath.Base(msg.file)))
		return m, nil

	case tuiErrorMsg:
		m.failed++
		m.addLog(logError, fmt.Sprintf("%s: %s", filepath.Base(msg.file), msg.err))
		return m, nil

	case tuiWarnMsg:
		m.addLog(logWarn, msg.msg)
		return m, nil

	case tuiDoneMsg:
		m.finished = true
		m.scanning = false
		m.finalErr = msg.err
		return m, tea.Quit
	}
	return m, nil
}

func (m *tuiModel) addLog(level logLevel, text string) {
	m.logs = append(m.logs, logEntry{
		ts:    time.Now().Format("15:04:05"),
		level: level,
		text:  text,
	})
	if len(m.logs) > maxStoredLogs {
		m.logs = m.logs[len(m.logs)-maxStoredLogs:]
	}
}

func (m tuiModel) View() string {
	boxWidth := m.boxWidth()
	innerWidth := m.innerWidth()

	// Header
	badges := titleBadgeStyle.Render("gphotos-turbo")
	if m.dryRun {
		badges += " " + dryRunBadgeStyle.Render("DRY-RUN")
	}
	if m.scanning {
		badges += " " + scanBadgeStyle.Render("SCANNING")
	}
	meta := fmt.Sprintf("%s • j=%d • batch=%d", m.account, m.concurrency, m.batchSize)
	var header string
	if lipgloss.Width(badges)+2+lipgloss.Width(meta) <= innerWidth {
		header = badges + "  " + mutedStyle.Render(meta) + "\n" +
			mutedStyle.Render(truncate("Source: "+m.source, innerWidth))
	} else {
		header = badges + "\n" +
			mutedStyle.Render(truncate(meta, innerWidth)) + "\n" +
			mutedStyle.Render(truncate("Source: "+m.source, innerWidth))
	}
	headerBox := cardStyle.Width(boxWidth).Render(header)

	// Main progress + stats card
	done := m.uploaded + m.failed
	var bodyParts []string
	if m.scanning {
		bodyParts = append(bodyParts, sectionLabelStyle.Render("SCAN"))
		scanLine := fmt.Sprintf("%s Checking %s files  •  %s to upload  •  %s skipped",
			m.spinner.View(),
			lipgloss.NewStyle().Bold(true).Foreground(colorPrimary).Render(fmt.Sprintf("%d", m.scanChecked)),
			lipgloss.NewStyle().Bold(true).Foreground(colorSuccess).Render(fmt.Sprintf("%d", m.scanQueued)),
			lipgloss.NewStyle().Bold(true).Foreground(colorMuted).Render(fmt.Sprintf("%d", m.scanSkipped)),
		)
		bodyParts = append(bodyParts, truncate(scanLine, innerWidth))
	} else {
		pct := 0.0
		if m.total > 0 {
			pct = float64(done) / float64(m.total)
			if pct > 1 {
				pct = 1
			}
		}
		metaRight := fmt.Sprintf(" %5.1f%%  %d / %d", pct*100, done, m.total)
		barW := innerWidth - len(metaRight)
		if barW < 12 {
			barW = 12
		}
		barLine := renderMaterialGradientBar(barW, pct) + mutedStyle.Render(metaRight)
		bodyParts = append(bodyParts, sectionLabelStyle.Render("PROGRESS"), barLine)
		if m.lastFile != "" {
			rel := m.lastFile
			if r, err := filepath.Rel(m.source, m.lastFile); err == nil && !strings.HasPrefix(r, "..") {
				rel = r
			}
			bodyParts = append(bodyParts, mutedStyle.Render(truncate("Latest: "+rel, innerWidth)))
		}
	}
	bodyParts = append(bodyParts, "", m.renderStats(innerWidth))
	bodyBox := cardStyle.Width(boxWidth).Render(strings.Join(bodyParts, "\n"))

	footer := mutedStyle.Render("Press q or ctrl+c to stop (resumable)")
	if m.finished {
		footer = mutedStyle.Render("Finished.")
	}

	// Reserve 1 line for "ACTIVITY" header + 1 row bottom margin to prevent alt-screen ghosting.
	usedLines := lipgloss.Height(headerBox) + lipgloss.Height(bodyBox) + lipgloss.Height(footer) + 4
	maxLogs := m.height - usedLines
	if maxLogs < 1 {
		maxLogs = 1
	}

	startIdx := 0
	if len(m.logs) > maxLogs {
		startIdx = len(m.logs) - maxLogs
	}

	visible := m.logs[startIdx:]
	logLines := make([]string, 0, len(visible)+1)
	logLines = append(logLines, sectionLabelStyle.Render("ACTIVITY"))
	maxTextWidth := innerWidth - 11 // "HH:MM:SS ✓ "
	if maxTextWidth < 10 {
		maxTextWidth = 10
	}
	if len(visible) == 0 {
		logLines = append(logLines, mutedStyle.Render("Waiting for events..."))
	} else {
		for _, entry := range visible {
			var icon string
			switch entry.level {
			case logSuccess:
				icon = lipgloss.NewStyle().Foreground(colorSuccess).Render("✓")
			case logRetry:
				icon = lipgloss.NewStyle().Foreground(colorWarn).Render("↻")
			case logWarn:
				icon = lipgloss.NewStyle().Foreground(colorWarn).Render("!")
			case logError:
				icon = lipgloss.NewStyle().Foreground(colorError).Render("✗")
			default:
				icon = lipgloss.NewStyle().Foreground(colorPrimary).Render("•")
			}
			line := fmt.Sprintf("%s %s %s", mutedStyle.Render(entry.ts), icon, truncate(entry.text, maxTextWidth))
			logLines = append(logLines, line)
		}
	}
	logBox := cardStyle.Width(boxWidth).Render(strings.Join(logLines, "\n"))

	return strings.Join([]string{
		headerBox,
		bodyBox,
		logBox,
		footer,
	}, "\n")
}

// renderMaterialGradientBar renders a smooth full-width Material 3 / Google
// multi-stop gradient (Blue -> Cyan -> Green -> Yellow) so low percentages
// look silky and natural instead of compressing the entire gradient into 2 cells.
func renderMaterialGradientBar(width int, pct float64) string {
	stops := []colorful.Color{
		mustHex("#4285F4"), // Google Blue
		mustHex("#78D9EC"), // Material Cyan 300
		mustHex("#81C995"), // Material Green 300
		mustHex("#FDD663"), // Material Yellow 300
	}
	filled := int(pct * float64(width))
	if pct > 0 && filled == 0 {
		filled = 1
	}
	if filled > width {
		filled = width
	}

	var b strings.Builder
	trackStyle := lipgloss.NewStyle().Foreground(colorTrack)
	for i := 0; i < width; i++ {
		if i < filled {
			t := 0.0
			if width > 1 {
				t = float64(i) / float64(width-1)
			}
			c := sampleGradient(stops, t)
			b.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color(c.Hex())).Render("━"))
		} else {
			b.WriteString(trackStyle.Render("─"))
		}
	}
	return b.String()
}

func mustHex(h string) colorful.Color {
	c, _ := colorful.Hex(h)
	return c
}

func sampleGradient(stops []colorful.Color, t float64) colorful.Color {
	if t <= 0 {
		return stops[0]
	}
	if t >= 1 {
		return stops[len(stops)-1]
	}
	scaled := t * float64(len(stops)-1)
	idx := int(scaled)
	frac := scaled - float64(idx)
	return stops[idx].BlendLab(stops[idx+1], frac)
}

func formatBytes(n int64) string {
	const (
		KB = 1024.0
		MB = 1024.0 * KB
		GB = 1024.0 * MB
	)
	f := float64(n)
	switch {
	case f >= GB:
		return fmt.Sprintf("%.2f GB", f/GB)
	case f >= MB:
		return fmt.Sprintf("%.1f MB", f/MB)
	case f >= KB:
		return fmt.Sprintf("%.0f KB", f/KB)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func (m *tuiModel) updateSmoothedMetrics() {
	now := time.Now()
	if !m.lastSample.IsZero() && now.Sub(m.lastSample) < 5*time.Second {
		return
	}
	uElapsed := now.Sub(m.uploadStart).Seconds()
	if uElapsed < 5 || m.uploaded == 0 {
		return
	}
	m.lastSample = now

	// Cumulative average blended with EMA for stable, jump-free rate & ETA.
	avgRate := float64(m.uploaded) / uElapsed * 60
	if m.smoothRate == 0 {
		m.smoothRate = avgRate
	} else {
		m.smoothRate = 0.25*avgRate + 0.75*m.smoothRate
	}

	if m.bytesTotal > 0 {
		avgMBps := float64(m.bytesTotal) / (1024 * 1024) / uElapsed
		if m.smoothMBps == 0 {
			m.smoothMBps = avgMBps
		} else {
			m.smoothMBps = 0.25*avgMBps + 0.75*m.smoothMBps
		}
	}

	if !m.scanning && m.smoothRate > 0 {
		remaining := m.total - (m.uploaded + m.failed)
		if remaining <= 0 {
			m.cachedETA = "0s"
		} else {
			eta := time.Duration(float64(remaining)/m.smoothRate*60) * time.Second
			m.cachedETA = formatETA(eta)
		}
	}
}

func formatETA(d time.Duration) string {
	d = d.Truncate(time.Second)
	if d >= time.Hour {
		h := int(d.Hours())
		m := int(d.Minutes()) % 60
		return fmt.Sprintf("%dh%02dm", h, m)
	}
	if d >= 10*time.Minute {
		m := int(d.Minutes())
		return fmt.Sprintf("%dm", m)
	}
	return d.String()
}

func (m tuiModel) renderStats(innerWidth int) string {
	elapsed := time.Since(m.startTime).Truncate(time.Second)
	rateStr := "—"
	etaStr := "scanning…"
	mbStr := "—"

	if m.smoothRate > 0 {
		rateStr = fmt.Sprintf("%.0f/min", m.smoothRate)
	}
	if m.smoothMBps > 0 {
		mbStr = fmt.Sprintf("%.1f MB/s", m.smoothMBps)
	}
	if !m.scanning {
		if m.cachedETA != "" {
			etaStr = m.cachedETA
		} else {
			etaStr = "—"
		}
	}

	col := func(label, val string, c lipgloss.Color) string {
		return fmt.Sprintf("%s %s",
			statLabelStyle.Render(label),
			lipgloss.NewStyle().Bold(true).Foreground(c).Render(val),
		)
	}

	items := []string{
		col("UPLOADED", fmt.Sprintf("%d", m.uploaded), colorSuccess),
		col("SKIPPED", fmt.Sprintf("%d", m.scanSkipped), colorMuted),
		col("FAILED", fmt.Sprintf("%d", m.failed), colorError),
		col("RETRIES", fmt.Sprintf("%d", m.retries), colorWarn),
		col("DATA", formatBytes(m.bytesTotal), colorCyan),
		col("SPEED", mbStr, colorPrimary),
		col("RATE", rateStr, colorPrimary),
		col("ELAPSED", elapsed.String(), colorMuted),
		col("ETA", etaStr, colorPurple),
	}

	if innerWidth >= 112 {
		return strings.Join(items[:5], "   ") + "\n" + strings.Join(items[5:], "   ")
	}
	if innerWidth >= 60 {
		row1 := strings.Join(items[:4], "   ")
		row2 := strings.Join(items[4:], "   ")
		return row1 + "\n" + row2
	}
	row1 := strings.Join(items[:2], "   ")
	row2 := strings.Join(items[2:4], "   ")
	row3 := strings.Join(items[4:7], "  ")
	row4 := strings.Join(items[7:], "   ")
	return strings.Join([]string{row1, row2, row3, row4}, "\n")
}

func (m tuiModel) summaryLine() string {
	elapsed := time.Since(m.startTime).Truncate(time.Second)
	status := "Done"
	if m.cancelled {
		status = "Stopped (resumable)"
	} else if m.finalErr != nil {
		status = "Error"
	}
	return fmt.Sprintf("[%s] uploaded=%d failed=%d retries=%d elapsed=%s",
		status, m.uploaded, m.failed, m.retries, elapsed)
}

func truncate(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	if maxLen == 1 {
		return "…"
	}
	return string(r[:maxLen-1]) + "…"
}
