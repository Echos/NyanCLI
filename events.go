package main

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// allEventNames はサポートする NyanFi 互換イベント名の一覧。
var allEventNames = []string{
	"OnAppStart",
	"OnAppClose",
	"OnCurChange",
	"OnTabChange",
	"OnFindOpend",
	"OnTvOpened",
	"OnTvClosed",
	"OnIvOpened",
	"OnIvClosed",
	"OnArcOpend",
}

func canonicalEventName(name string) string {
	low := strings.ToLower(strings.TrimSpace(name))
	for _, ev := range allEventNames {
		if strings.ToLower(ev) == low {
			return ev
		}
	}
	return ""
}

func eventCommand(cfg EventsConfig, name string) (canon, cmd string) {
	canon = canonicalEventName(name)
	switch canon {
	case "OnAppStart":
		return canon, cfg.OnAppStart
	case "OnAppClose":
		return canon, cfg.OnAppClose
	case "OnCurChange":
		return canon, cfg.OnCurChange
	case "OnTabChange":
		return canon, cfg.OnTabChange
	case "OnFindOpend":
		return canon, cfg.OnFindOpend
	case "OnTvOpened":
		return canon, cfg.OnTvOpened
	case "OnTvClosed":
		return canon, cfg.OnTvClosed
	case "OnIvOpened":
		return canon, cfg.OnIvOpened
	case "OnIvClosed":
		return canon, cfg.OnIvClosed
	case "OnArcOpend":
		return canon, cfg.OnArcOpend
	default:
		return "", ""
	}
}

// fireEvent は設定されたイベントハンドラを非再帰ガード付きで実行する。
func (m *model) fireEvent(name string) tea.Cmd {
	if m == nil || m.appCfg == nil {
		return nil
	}
	canon, raw := eventCommand(m.appCfg.Events, name)
	raw = strings.TrimSpace(raw)
	if canon == "" || raw == "" {
		return nil
	}
	if m.firingEvents == nil {
		m.firingEvents = map[string]bool{}
	}
	if m.firingEvents[canon] {
		return nil
	}
	m.firingEvents[canon] = true
	defer delete(m.firingEvents, canon)

	m.addOpLog("Event " + canon + ": " + raw)
	m.eventHistory = append(m.eventHistory, canon)
	return m.runExeCommands(raw, "", nil)
}

func (m *model) queueEvent(name string) {
	if cmd := m.fireEvent(name); cmd != nil {
		m.pendingEventCmds = append(m.pendingEventCmds, cmd)
	}
}

func (m *model) drainEventCmds() tea.Cmd {
	if len(m.pendingEventCmds) == 0 {
		return nil
	}
	cmds := append([]tea.Cmd(nil), m.pendingEventCmds...)
	m.pendingEventCmds = nil
	if len(cmds) == 1 {
		return cmds[0]
	}
	return tea.Batch(cmds...)
}

func (m *model) triggerStartupEvents() tea.Cmd {
	if m == nil || m.startupEventFired {
		return nil
	}
	m.startupEventFired = true
	return m.fireEvent("OnAppStart")
}

func (m *model) quitApp() tea.Cmd {
	if m != nil {
		_ = m.fireEvent("OnAppClose")
		m.cancelPreviewWork()
		if m.tasks != nil {
			m.tasks.CancelAll()
		}
	}
	killAllManagedProcesses()
	dragOutCloseHook(dragOutCloseAll)
	return tea.Quit
}
