package server

import (
	"encoding/json"
	"sync"
	"sync/atomic"

	"github.com/Autumn-27/artex/db"
)

type encodedActivity struct {
	id     int64
	nodeID *int64
	data   []byte
}

// Broadcaster 按任务广播已保存的活动；数据库负责重连时的历史补偿。
type Broadcaster struct {
	mu          sync.Mutex
	subs        map[string]map[chan db.Activity]struct{}     // task id -> set of subscriber channels
	encSubs     map[string]map[chan encodedActivity]struct{} // task id -> pre-marshaled SSE subscribers
	encSubCount atomic.Int64
}

func NewBroadcaster() *Broadcaster {
	return &Broadcaster{
		subs:    map[string]map[chan db.Activity]struct{}{},
		encSubs: map[string]map[chan encodedActivity]struct{}{},
	}
}

// Subscribe returns a buffered channel of activities for a task plus an
// unsubscribe func the caller must invoke (defer) to release it.
func (b *Broadcaster) Subscribe(task string) (<-chan db.Activity, func()) {
	ch := make(chan db.Activity, 256)
	b.mu.Lock()
	if b.subs[task] == nil {
		b.subs[task] = map[chan db.Activity]struct{}{}
	}
	b.subs[task][ch] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			b.mu.Lock()
			if m := b.subs[task]; m != nil {
				if _, exists := m[ch]; exists {
					delete(m, ch)
					close(ch)
				}
				if len(m) == 0 {
					delete(b.subs, task)
				}
			}
			b.mu.Unlock()
		})
	}
}

// SubscribeEncoded returns a buffered channel carrying activities whose SSE JSON
// payload is marshaled once per Publish instead of once per subscriber.
func (b *Broadcaster) SubscribeEncoded(task string) (<-chan encodedActivity, func()) {
	ch := make(chan encodedActivity, 256)
	b.mu.Lock()
	if b.encSubs == nil {
		b.encSubs = map[string]map[chan encodedActivity]struct{}{}
	}
	if b.encSubs[task] == nil {
		b.encSubs[task] = map[chan encodedActivity]struct{}{}
	}
	b.encSubs[task][ch] = struct{}{}
	b.encSubCount.Add(1)
	b.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			b.mu.Lock()
			if m := b.encSubs[task]; m != nil {
				if _, exists := m[ch]; exists {
					delete(m, ch)
					b.encSubCount.Add(-1)
					close(ch)
				}
				if len(m) == 0 {
					delete(b.encSubs, task)
				}
			}
			b.mu.Unlock()
		})
	}
}

// Publish 非阻塞广播活动；缓冲满时先移除并关闭订阅，阻止后续帧越过缺口。
// handler 读完已排队的前缀后退出，客户端从最后收到的 ID 重连补偿。
// 此处保留发布顺序；数据库 ID 分配与并发发布的排序由调用方负责。
func (b *Broadcaster) Publish(task string, a db.Activity) {
	var data []byte
	if b.encSubCount.Load() > 0 {
		data, _ = json.Marshal(activityDTO(a))
	}
	sentRaw := false
	for {
		b.mu.Lock()
		if !sentRaw {
			for ch := range b.subs[task] {
				select {
				case ch <- a:
				default:
					delete(b.subs[task], ch)
					close(ch)
				}
			}
			if len(b.subs[task]) == 0 {
				delete(b.subs, task)
			}
			sentRaw = true
		}
		encSet := b.encSubs[task]
		if len(encSet) > 0 && data == nil {
			b.mu.Unlock()
			data, _ = json.Marshal(activityDTO(a))
			continue
		}
		if len(encSet) > 0 {
			enc := encodedActivity{id: a.ID, nodeID: a.NodeID, data: data}
			for ch := range encSet {
				select {
				case ch <- enc:
				default:
					delete(encSet, ch)
					b.encSubCount.Add(-1)
					close(ch)
				}
			}
			if len(encSet) == 0 {
				delete(b.encSubs, task)
			}
		}
		b.mu.Unlock()
		return
	}
}
