package tasks

import (
	"testing"
	"time"
)

// A slow subscriber whose buffer is full used to miss the terminal event and wait forever.
func TestDeployTaskFinishClosesSubscribersEvenWhenBufferFull(t *testing.T) {
	task := &deployTask{
		status:         "running",
		instanceStatus: map[string]DeployInstanceState{},
		subs:           make(map[chan DeployTaskEvent]struct{}),
	}
	ch := make(chan DeployTaskEvent, 4)
	task.subs[ch] = struct{}{}
	for i := 0; i < 10; i++ { // overflow the buffer
		task.emitLog("d", "", "log", "line")
	}
	task.finish("success", "部署成功", "")

	deadline := time.After(time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return // closed: the WS handler resyncs with a final snapshot
			}
		case <-deadline:
			t.Fatal("subscriber channel was never closed after finish")
		}
	}
}

func TestInitTaskFinishClosesSubscribers(t *testing.T) {
	task := &initTask{status: "running", subs: make(map[chan InitTaskEvent]struct{})}
	ch := make(chan InitTaskEvent, 1)
	task.subs[ch] = struct{}{}
	task.appendLog("a")
	task.appendLog("b") // dropped: buffer full
	task.finish("success", "", "done")
	<-ch // the buffered log line
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("expected closed channel")
		}
	case <-time.After(time.Second):
		t.Fatal("subscriber channel was never closed after finish")
	}
}
