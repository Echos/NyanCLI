package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// 失敗したタスクの操作ログに「完了: 0件」と残さない
func TestTaskFailureNotLoggedAsDone(t *testing.T) {
	if got := taskFailLog("移動 1件 (dir)", "未対応", "移動 完了: 0件 → wsl:/tmp"); got != "[失敗] 移動 1件 (dir): 未対応" {
		t.Errorf("0 件: %q", got)
	}
	if got := taskFailLog("コピー 3件 (a)", "切れた", "コピー 完了: 2件 → /d"); !strings.Contains(got, "2件は済んだ") || strings.Contains(got, "完了") {
		t.Errorf("途中まで: %q", got)
	}
	q := newTaskQueue(1)
	q.Submit("Move", "移動 1件 (dir)", "src", "dst", false, func(ctx context.Context, upd func(func(*TaskProgress)), ask func(ConflictPrompt) ConflictChoice) (string, any, error) {
		return "移動 完了: 0件 → wsl:/tmp", nil, errors.New("フォルダは未対応")
	})
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-q.events:
			if fin, ok := ev.(taskFinishedMsg); ok {
				if strings.Contains(fin.OpLog, "完了") || !strings.Contains(fin.OpLog, "[失敗]") || fin.Err == "" {
					t.Fatalf("失敗を完了と記録した: oplog=%q err=%q", fin.OpLog, fin.Err)
				}
				return
			}
		case <-deadline:
			t.Fatal("終わらない")
		}
	}
}
