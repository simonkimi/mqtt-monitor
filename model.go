package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

type serverView struct {
	id, name string
	data     *ui.Signal[ServerSnapshot]
	busy     *ui.Signal[bool]
	expanded *ui.Signal[bool]
}

type topicNode struct {
	key, path, name string
	count, own      *ui.Signal[int]
	kids            *ui.Signal[[]*topicNode]
}

type app struct {
	manager       *Manager
	configError   string
	servers       []*serverView
	selected      *ui.Signal[string]
	topicKey      *ui.Signal[string]
	messageID     *ui.Signal[uint64]
	selectedTopic string
	nodes         map[string]*topicNode
	roots         *ui.Signal[[]*topicNode]
	expanded      *ui.Set[string]
	messages      *ui.Signal[[]*Message]
	followLatest  *ui.Signal[bool]
	detail        *ui.Signal[string]
	metadata      *ui.Signal[string]
	notice        *ui.Signal[string]
	sidebarWidth  *ui.Signal[float32]
	topicsWidth   *ui.Signal[float32]
	upperPercent  *ui.Signal[float32]
	disposed      atomic.Bool
}

func newApp(manager *Manager, configErr error) *app {
	a := &app{manager: manager, selected: ui.NewSignal(""), topicKey: ui.NewSignal(""),
		messageID: ui.NewSignal(uint64(0)), nodes: make(map[string]*topicNode),
		roots: ui.NewSignalFunc([]*topicNode(nil), slices.Equal[[]*topicNode]), expanded: ui.NewSet[string](),
		messages:     ui.NewSignalFunc([]*Message(nil), slices.Equal[[]*Message]),
		followLatest: ui.NewSignal(true),
		detail:       ui.NewSignal(""), metadata: ui.NewSignal(""), notice: ui.NewSignal(""),
		sidebarWidth: ui.NewSignal(float32(300)), topicsWidth: ui.NewSignal(float32(300)), upperPercent: ui.NewSignal(float32(66))}
	if configErr != nil {
		a.configError = configErr.Error()
	}
	for _, snap := range manager.Snapshot() {
		a.servers = append(a.servers, &serverView{id: snap.ID, name: snap.Name,
			data: ui.NewSignalFunc(snap, nil), busy: ui.NewSignal(false), expanded: ui.NewSignal(false)})
	}
	if len(a.servers) > 0 {
		a.selected.Set(a.servers[0].id)
	}
	a.apply(manager.Snapshot())
	return a
}

func (a *app) operate(v *serverView, start bool) {
	c := ui.Current()
	v.busy.Set(true)
	go func() {
		if start {
			_ = a.manager.Start(v.id)
		} else {
			_ = a.manager.Stop(v.id)
		}
		c.Post(func() {
			if !a.disposed.Load() {
				v.busy.Set(false)
				a.apply(a.manager.Snapshot())
			}
		})
	}()
}

func (a *app) apply(snapshots []ServerSnapshot) {
	for _, snap := range snapshots {
		for _, v := range a.servers {
			if v.id == snap.ID {
				v.data.Set(snap)
				break
			}
		}
	}
	a.rebuildTopics()
	a.refreshHistory()
}

func (a *app) selectServer(id string) {
	if a.selected.Peek() == id {
		return
	}
	a.selected.Set(id)
	a.topicKey.Set("")
	a.selectedTopic = ""
	a.expanded.Clear()
	a.nodes = make(map[string]*topicNode)
	a.resetDetail()
	a.rebuildTopics()
	a.refreshHistory()
}

func (a *app) currentServer() ServerSnapshot {
	for _, v := range a.servers {
		if v.id == a.selected.Peek() {
			return v.data.Peek()
		}
	}
	return ServerSnapshot{}
}

// Nodes keep their identity and update only their mutable signals as messages arrive.
func (a *app) rebuildTopics() {
	type counts struct {
		count, own int
		kids       []string
	}
	stats := make(map[string]*counts)
	var roots []string
	for _, msg := range a.currentServer().Messages {
		parts := strings.Split(msg.Topic, "/")
		for i := range parts {
			path := strings.Join(parts[:i+1], "/")
			key := "topic:" + path
			if stats[key] == nil {
				stats[key] = &counts{}
				if i == 0 {
					roots = append(roots, key)
				} else {
					parent := stats["topic:"+strings.Join(parts[:i], "/")]
					parent.kids = append(parent.kids, key)
				}
			}
			stats[key].count++
			if i == len(parts)-1 {
				stats[key].own++
			}
		}
	}
	for key := range stats {
		if a.nodes[key] == nil {
			path := strings.TrimPrefix(key, "topic:")
			parts := strings.Split(path, "/")
			name := parts[len(parts)-1]
			if name == "" {
				name = "(空层级)"
			}
			a.nodes[key] = &topicNode{key: key, path: path, name: name, count: ui.NewSignal(0), own: ui.NewSignal(0), kids: ui.NewSignalFunc([]*topicNode(nil), slices.Equal[[]*topicNode])}
			a.expanded.Add(key)
		}
	}
	for key, n := range a.nodes {
		st := stats[key]
		if st == nil {
			delete(a.nodes, key)
			a.expanded.Delete(key)
			continue
		}
		n.count.Set(st.count)
		n.own.Set(st.own)
		sort.Strings(st.kids)
		var kids []*topicNode
		for _, child := range st.kids {
			kids = append(kids, a.nodes[child])
		}
		n.kids.Set(kids)
	}
	sort.Strings(roots)
	var nodes []*topicNode
	for _, key := range roots {
		nodes = append(nodes, a.nodes[key])
	}
	a.roots.Set(nodes)
}

func (a *app) chooseTopic() {
	key := a.topicKey.Peek()
	if n := a.nodes[key]; n != nil {
		if n.own.Peek() == 0 {
			a.expanded.Toggle(key)
			a.topicKey.Set(a.selectedTopic)
			return
		}
		a.selectedTopic = key
		a.resetDetail()
		a.refreshHistory()
	}
}

func (a *app) clearTopic(serverID, topic string) {
	selectedMessage := a.messageID.Peek()
	a.manager.ClearTopic(serverID, topic)
	a.apply(a.manager.Snapshot())
	if selectedMessage != 0 && a.messageID.Peek() == 0 {
		// Clearing history is intentional, rather than retention expiry.
		a.resetDetail()
	}
}

func (a *app) refreshHistory() {
	n := a.nodes[a.selectedTopic]
	var messages []*Message
	if n != nil && n.own.Peek() > 0 {
		for _, msg := range a.currentServer().Messages {
			if msg.Topic == n.path {
				messages = append(messages, msg)
			}
		}
	} else {
		a.topicKey.Set("")
		a.selectedTopic = ""
	}
	slices.Reverse(messages)
	a.messages.Set(messages)
	if a.messageID.Peek() != 0 && a.currentMessage() == nil {
		a.resetDetail()
		a.notice.Set("所选消息已超出历史保留范围")
	}
}

func (a *app) resetDetail() {
	a.messageID.Set(0)
	a.detail.Set("")
	a.metadata.Set("")
	a.notice.Set("")
}

func (a *app) currentMessage() *Message {
	for _, msg := range a.messages.Peek() {
		if msg.ID == a.messageID.Peek() {
			return msg
		}
	}
	return nil
}

func (a *app) showMessage() {
	m := a.currentMessage()
	if m == nil {
		a.resetDetail()
		return
	}
	a.metadata.Set(fmt.Sprintf("%s  |  %s  |  Client %s  |  QoS %d  |  Retain %t  |  %d 字节", m.ReceivedAt.Format("2006-01-02 15:04:05.000"), m.Topic, m.ClientID, m.QoS, m.Retain, len(m.Payload)))
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, m.Payload, "", "  "); err != nil || !utf8.Valid(m.Payload) {
		a.detail.Set(strings.ToValidUTF8(string(m.Payload), "�"))
		if err != nil {
			a.notice.Set("JSON 解析失败：" + err.Error())
		} else {
			a.notice.Set("JSON 编码错误：payload 不是有效 UTF-8")
		}
	} else {
		a.detail.Set(formatted.String())
		a.notice.Set("")
	}
}

func payloadPreview(payload []byte) string {
	runes := []rune(strings.Join(strings.Fields(string(payload)), " "))
	if len(runes) > 100 {
		return string(runes[:100]) + "…"
	}
	return string(runes)
}

func onOff(on bool) string {
	if on {
		return "开启"
	}
	return "关闭"
}
