package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type TaskState string

const (
	TaskQueued   TaskState = "queued"
	TaskRunning  TaskState = "running"
	TaskPaused   TaskState = "paused"
	TaskConflict TaskState = "conflict"
	TaskDone     TaskState = "done"
	TaskError    TaskState = "error"
	TaskCanceled TaskState = "cancelled"
)

type ConflictAction int

const (
	ConflictCancel ConflictAction = iota
	ConflictOverwrite
	ConflictOverwriteNewer
	ConflictSkip
	ConflictAutoRename
)

type ConflictChoice struct {
	Action   ConflictAction
	ApplyAll bool
}

type ConflictPrompt struct {
	TaskID  int
	SrcPath string
	DstPath string
	SrcSize int64
	DstSize int64
	SrcTime time.Time
	DstTime time.Time
	Reply   chan ConflictChoice
}

type TaskProgress struct {
	ID         int
	Kind       string // CPY / MOV / DEL / ARC / FND / SIZ
	Label      string
	Src        string
	Dst        string
	TotalFiles int
	DoneFiles  int
	TotalBytes int64
	DoneBytes  int64
	SpeedBPS   int64
	State      TaskState
	Err        string
	StartedAt  time.Time
	EndedAt    time.Time
}

func (t TaskProgress) Percent() int {
	if t.TotalBytes > 0 {
		p := int(t.DoneBytes * 100 / t.TotalBytes)
		if p > 100 {
			p = 100
		}
		return p
	}
	if t.TotalFiles > 0 {
		p := t.DoneFiles * 100 / t.TotalFiles
		if p > 100 {
			p = 100
		}
		return p
	}
	return 0
}

type managedTask struct {
	progress TaskProgress
	ctx      context.Context
	cancel   context.CancelFunc
	paused   atomic.Bool
	pauseMu  sync.Mutex
	pauseCnd *sync.Cond

	conflictAll *ConflictAction
}

func (mt *managedTask) waitIfPaused() error {
	if !mt.paused.Load() {
		return mt.ctx.Err()
	}
	mt.pauseMu.Lock()
	defer mt.pauseMu.Unlock()
	for mt.paused.Load() {
		if mt.ctx.Err() != nil {
			return mt.ctx.Err()
		}
		mt.pauseCnd.Wait()
	}
	return mt.ctx.Err()
}

func (mt *managedTask) setPaused(p bool) {
	mt.paused.Store(p)
	mt.pauseMu.Lock()
	if !p {
		mt.pauseCnd.Broadcast()
	}
	mt.pauseMu.Unlock()
}

// TaskQueue はバックグラウンドタスクを最大 maxTasks 並列で管理する。
type TaskQueue struct {
	mu       sync.Mutex
	nextID   int
	tasks    map[int]*managedTask
	order    []int
	sem      chan struct{}
	events   chan tea.Msg
	conflict chan ConflictPrompt
}

type taskProgressMsg struct{}
type taskConflictMsg ConflictPrompt
type taskFinishedMsg struct {
	ID      int
	Kind    string
	Label   string
	Err     string
	Reload  bool
	OpLog   string
	Payload any // CalcDirSize / FindFile 等の結果受け渡し用
}

func newTaskQueue(maxWorkers int) *TaskQueue {
	if maxWorkers < 1 {
		maxWorkers = 4
	}
	return &TaskQueue{
		tasks:    map[int]*managedTask{},
		sem:      make(chan struct{}, maxWorkers),
		events:   make(chan tea.Msg, 128),
		conflict: make(chan ConflictPrompt, 4),
	}
}

// Submit は非同期ジョブをキューに投入する。
func (q *TaskQueue) Submit(kind, label, src, dst string, reload bool, fn func(ctx context.Context, upd func(func(*TaskProgress)), askConflict func(ConflictPrompt) ConflictChoice) (string, any, error)) int {
	q.mu.Lock()
	q.nextID++
	id := q.nextID
	ctx, cancel := context.WithCancel(context.Background())
	mt := &managedTask{
		progress: TaskProgress{
			ID:        id,
			Kind:      kind,
			Label:     label,
			Src:       src,
			Dst:       dst,
			State:     TaskQueued,
			StartedAt: time.Now(),
		},
		ctx:    ctx,
		cancel: cancel,
	}
	mt.pauseCnd = sync.NewCond(&mt.pauseMu)
	q.tasks[id] = mt
	q.order = append(q.order, id)
	q.mu.Unlock()

	go func() {
		select {
		case q.sem <- struct{}{}:
		case <-ctx.Done():
			q.finishTask(id, TaskCanceled, "キャンセルされた", "", false, nil)
			return
		}
		defer func() { <-q.sem }()

		q.updateTask(id, func(p *TaskProgress) {
			p.State = TaskRunning
		})

		upd := func(f func(*TaskProgress)) {
			_ = mt.waitIfPaused()
			q.updateTask(id, f)
		}

		askConflict := func(cp ConflictPrompt) ConflictChoice {
			if mt.conflictAll != nil {
				return ConflictChoice{Action: *mt.conflictAll, ApplyAll: true}
			}
			q.updateTask(id, func(p *TaskProgress) { p.State = TaskConflict })
			cp.TaskID = id
			cp.Reply = make(chan ConflictChoice, 1)
			q.events <- taskConflictMsg(cp)
			select {
			case ch := <-cp.Reply:
				if ch.ApplyAll && ch.Action != ConflictCancel {
					act := ch.Action
					mt.conflictAll = &act
				}
				q.updateTask(id, func(p *TaskProgress) { p.State = TaskRunning })
				return ch
			case <-ctx.Done():
				return ConflictChoice{Action: ConflictCancel}
			}
		}

		opLog, payload, err := fn(ctx, upd, askConflict)
		// 失敗・中断したのに、操作ログに「完了: 0件」と残さない
		if ctx.Err() != nil {
			q.finishTask(id, TaskCanceled, "中断された", taskFailLog(label, "中断された", opLog), reload, payload)
			return
		}
		if err != nil {
			q.finishTask(id, TaskError, err.Error(), taskFailLog(label, err.Error(), opLog), reload, payload)
			return
		}
		q.finishTask(id, TaskDone, "", opLog, reload, payload)
	}()

	return id
}

func (q *TaskQueue) updateTask(id int, f func(*TaskProgress)) {
	q.mu.Lock()
	mt := q.tasks[id]
	if mt != nil {
		f(&mt.progress)
		if mt.progress.DoneBytes > 0 {
			el := time.Since(mt.progress.StartedAt).Seconds()
			if el > 0.1 {
				mt.progress.SpeedBPS = int64(float64(mt.progress.DoneBytes) / el)
			}
		}
	}
	q.mu.Unlock()
	select {
	case q.events <- taskProgressMsg{}:
	default:
	}
}

func (q *TaskQueue) finishTask(id int, st TaskState, errStr, opLog string, reload bool, payload any) {
	q.mu.Lock()
	mt := q.tasks[id]
	var tp TaskProgress
	if mt != nil {
		mt.progress.State = st
		mt.progress.Err = errStr
		mt.progress.EndedAt = time.Now()
		tp = mt.progress
	}
	q.mu.Unlock()
	q.events <- taskFinishedMsg{
		ID:      id,
		Kind:    tp.Kind,
		Label:   tp.Label,
		Err:     errStr,
		Reload:  reload,
		OpLog:   opLog,
		Payload: payload,
	}
}

func (q *TaskQueue) Snapshot() []TaskProgress {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]TaskProgress, 0, len(q.order))
	for i := len(q.order) - 1; i >= 0; i-- {
		if mt := q.tasks[q.order[i]]; mt != nil {
			out = append(out, mt.progress)
		}
	}
	return out
}

func (q *TaskQueue) ActiveBadge() string {
	q.mu.Lock()
	defer q.mu.Unlock()
	active := 0
	var first TaskProgress
	for _, id := range q.order {
		mt := q.tasks[id]
		if mt == nil {
			continue
		}
		st := mt.progress.State
		if st == TaskRunning || st == TaskQueued || st == TaskPaused || st == TaskConflict {
			if active == 0 {
				first = mt.progress
			}
			active++
		}
	}
	if active == 0 {
		return ""
	}
	pct := first.Percent()
	if pct > 0 {
		return fmt.Sprintf("⚙%d %s %d%%", active, first.Kind, pct)
	}
	return fmt.Sprintf("⚙%d %s", active, first.Kind)
}

func (q *TaskQueue) TogglePause(id int) {
	q.mu.Lock()
	mt := q.tasks[id]
	q.mu.Unlock()
	if mt == nil {
		return
	}
	p := !mt.paused.Load()
	mt.setPaused(p)
	q.updateTask(id, func(tp *TaskProgress) {
		if p {
			tp.State = TaskPaused
		} else {
			tp.State = TaskRunning
		}
	})
}

func (q *TaskQueue) Cancel(id int) {
	q.mu.Lock()
	mt := q.tasks[id]
	q.mu.Unlock()
	if mt != nil {
		mt.setPaused(false)
		mt.cancel()
	}
}

// CancelAll cancels all queued or running background tasks.
func (q *TaskQueue) CancelAll() {
	if q == nil {
		return
	}
	q.mu.Lock()
	list := make([]*managedTask, 0, len(q.tasks))
	for _, mt := range q.tasks {
		if mt != nil {
			list = append(list, mt)
		}
	}
	q.mu.Unlock()
	for _, mt := range list {
		mt.setPaused(false)
		mt.cancel()
	}
}

func (q *TaskQueue) ClearFinished() {
	q.mu.Lock()
	defer q.mu.Unlock()
	var keep []int
	for _, id := range q.order {
		mt := q.tasks[id]
		if mt == nil {
			continue
		}
		st := mt.progress.State
		if st == TaskDone || st == TaskError || st == TaskCanceled {
			delete(q.tasks, id)
		} else {
			keep = append(keep, id)
		}
	}
	q.order = keep
}

// waitEventCmd はタスクキューからのイベントを 1 件待つ Bubble Tea Cmd を返す。
func (q *TaskQueue) waitEventCmd() tea.Cmd {
	return func() tea.Msg {
		return <-q.events
	}
}

// taskFailLog は、失敗・中断したタスクの操作ログの 1 行 (「完了」と書かない。済んだ件数があれば添える)
func taskFailLog(label, reason, summary string) string {
	line := "[失敗] " + label + ": " + reason
	if i := strings.Index(summary, "完了: "); i >= 0 {
		done := strings.Fields(summary[i+len("完了: "):])
		if len(done) > 0 && done[0] != "0件" {
			line += " (" + done[0] + "は済んだ)"
		}
	}
	return line
}
