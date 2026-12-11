package main

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/mochi-mqtt/server/v2/packets"
)

func click(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("click %q: %v; texts: %q", label, err, tt.Texts())
	}
}

func checkReactive(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if effects := tt.StaticEffects(); len(effects) > 0 {
		t.Errorf("static effects: %v", effects)
	}
}

func fixtureMessage(m *Manager, server, topic, payload string) {
	m.record(server, 0, "device-001", packets.Packet{TopicName: topic, Payload: []byte(payload)})
}

func TestViewMessageFlow(t *testing.T) {
	m := testManager(t, Config{Servers: map[string]ServerConfig{
		"a": {Name: "MQTT A", Port: 1883, HistoryLimit: 4}, "b": {Name: "MQTT B", Port: 8883},
	}})
	fixtureMessage(m, "a", "device", `{"parent":true}`)
	fixtureMessage(m, "a", "device/status", `{"old":1}`)
	fixtureMessage(m, "a", "device/status", `{"id":9007199254740993,"状态":"在线"}`)
	fixtureMessage(m, "b", "device/status", `{"server":"b"}`)
	a := newApp(m, nil)
	tt := ui.NewTester(a.view, 1440, 900)
	defer tt.Close()
	click(t, tt, "Topic device")
	if len(a.messages.Peek()) != 1 {
		t.Fatal("parent topic included descendant messages")
	}
	// Descendants are visible by default.
	click(t, tt, "Topic device/status")
	if len(a.messages.Peek()) != 2 || a.messages.Peek()[0].ID != 2 || a.messages.Peek()[1].ID != 3 {
		t.Fatal("wrong topic history or order")
	}
	click(t, tt, "消息 3")
	if !strings.Contains(a.detail.Peek(), "9007199254740993") || !strings.Contains(a.detail.Peek(), "在线") {
		t.Fatalf("JSON detail: %s", a.detail.Peek())
	}
	click(t, tt, "复制原文")
	if tt.Clipboard() != `{"id":9007199254740993,"状态":"在线"}` {
		t.Fatalf("clipboard: %s", tt.Clipboard())
	}
	root := a.nodes["topic:device"]
	fixtureMessage(m, "a", "device/status", `{"new":4}`)
	a.apply(m.Snapshot())
	tt.Frame()
	if a.messageID.Peek() != 3 || a.nodes["topic:device"] != root {
		t.Fatal("new message reset selection or node identity")
	}
	for range 3 {
		fixtureMessage(m, "a", "other", `null`)
	}
	a.apply(m.Snapshot())
	tt.Frame()
	if a.messageID.Peek() != 0 || a.detail.Peek() != "" || !strings.Contains(a.notice.Peek(), "保留范围") {
		t.Fatal("expired selection was retained")
	}
	click(t, tt, "MQTT B")
	if len(a.messages.Peek()) != 0 || a.topicKey.Peek() != "" {
		t.Fatal("server switch retained topic selection")
	}
	click(t, tt, "Topic device/status")
	click(t, tt, "消息 1")
	if !strings.Contains(a.detail.Peek(), `"b"`) {
		t.Fatal("other server's JSON not displayed")
	}
	checkReactive(t, tt)
	if output := os.Getenv("MQTT_MONITOR_SCREENSHOT_DIR"); output != "" {
		if err := os.MkdirAll(output, 0755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(output, "monitor.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHistoryFollowLatest(t *testing.T) {
	m := testManager(t, Config{Servers: map[string]ServerConfig{"a": {Port: 1883, HistoryLimit: 80}}})
	for range 80 {
		fixtureMessage(m, "a", "device/status", `{"ok":true}`)
	}
	a := newApp(m, nil)
	tt := ui.NewTester(a.view, 1440, 900)
	defer tt.Close()
	if !tt.Checked("跟随最新") {
		t.Fatal("follow latest should be enabled by default")
	}
	click(t, tt, "Topic device/status")
	for i, msg := range a.messages.Peek() {
		if msg.ID != uint64(i+1) {
			t.Fatal("history is not in receive order")
		}
	}
	click(t, tt, "消息 80")
	fixtureMessage(m, "a", "device/status", `{"latest":81}`)
	a.apply(m.Snapshot())
	tt.Frame()
	if !tt.HasExactText("消息 81") || a.messages.Peek()[0].ID != 2 || a.messageID.Peek() != 80 {
		t.Fatal("history rollover did not follow the new message or changed selection")
	}
	click(t, tt, "跟随最新")
	if tt.Checked("跟随最新") {
		t.Fatal("follow latest checkbox did not turn off")
	}
	click(t, tt, "消息 81")
	tt.Key(0, ui.KeyHome)
	tt.Key(0, ui.KeyDown)
	click(t, tt, "消息 3")
	fixtureMessage(m, "a", "device/status", `{"latest":82}`)
	a.apply(m.Snapshot())
	tt.Frame()
	if tt.HasExactText("消息 82") || a.messageID.Peek() != 3 {
		t.Fatal("new message moved the view or selection while following was disabled")
	}
	click(t, tt, "跟随最新")
	click(t, tt, "消息 82")
	checkReactive(t, tt)
}

func TestTopicClearContextMenu(t *testing.T) {
	m := testManager(t, Config{Servers: map[string]ServerConfig{
		"a": {Name: "MQTT A", Port: 1883}, "b": {Name: "MQTT B", Port: 1884},
	}})
	for _, topic := range []string{"device/status", "device/status", "device/temp", "device2"} {
		fixtureMessage(m, "a", topic, `{"ok":true}`)
	}
	fixtureMessage(m, "b", "device/status", `{}`)
	a := newApp(m, nil)
	tt := ui.NewTester(a.view, 1440, 900)
	defer tt.Close()
	clearTopic := func(topic string) {
		t.Helper()
		if err := tt.RightClick("Topic " + topic); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(tt.Menu(), []string{"清空"}) {
			t.Fatalf("unexpected topic menu: %v", tt.Menu())
		}
		if err := tt.ChooseMenuItem("清空"); err != nil {
			t.Fatal(err)
		}
	}
	click(t, tt, "Topic device2")
	click(t, tt, "消息 4")
	clearTopic("device/status")
	if a.nodes["topic:device/status"] != nil || a.nodes["topic:device"].count.Peek() != 1 {
		t.Fatal("cleared topic or ancestor count was not updated")
	}
	if a.messageID.Peek() != 4 || a.detail.Peek() == "" {
		t.Fatal("clearing another topic changed the selected message")
	}
	click(t, tt, "Topic device/temp")
	click(t, tt, "消息 3")
	// A grouping node without its own messages can clear descendants.
	clearTopic("device")
	if a.nodes["topic:device"] != nil || a.nodes["topic:device/temp"] != nil || a.nodes["topic:device2"] == nil {
		t.Fatal("subtree clear removed the wrong topics")
	}
	if len(a.messages.Peek()) != 0 || a.topicKey.Peek() != "" || a.messageID.Peek() != 0 || a.detail.Peek() != "" || a.metadata.Peek() != "" || a.notice.Peek() != "" {
		t.Fatal("clearing the selected topic left history or detail")
	}
	fixtureMessage(m, "a", "device/status", `{"new":true}`)
	a.apply(m.Snapshot())
	tt.Frame()
	click(t, tt, "Topic device/status")
	if len(a.messages.Peek()) != 1 || a.messages.Peek()[0].ID != 5 {
		t.Fatal("cleared history returned or new history was not displayed")
	}
	click(t, tt, "MQTT B")
	click(t, tt, "Topic device/status")
	if len(a.messages.Peek()) != 1 || a.messages.Peek()[0].ID != 1 {
		t.Fatal("clear affected another server")
	}
	checkReactive(t, tt)
}

func TestTopicEdgesAndInvalidJSON(t *testing.T) {
	m := testManager(t, Config{Servers: map[string]ServerConfig{"a": {Port: 1883}}})
	for _, topic := range []string{"/a", "a/", "a//b", "a/b", "设备/温度"} {
		fixtureMessage(m, "a", topic, "not-json")
	}
	a := newApp(m, nil)
	tt := ui.NewTester(a.view, 1024, 700)
	defer tt.Close()
	for _, topic := range []string{"/a", "a/", "a//b", "a/b", "设备/温度"} {
		if a.nodes["topic:"+topic] == nil || a.nodes["topic:"+topic].own.Peek() != 1 {
			t.Fatalf("topic identity lost: %q", topic)
		}
	}
	click(t, tt, "Topic a/b")
	click(t, tt, "消息 4")
	if a.detail.Peek() != "not-json" || !strings.Contains(a.notice.Peek(), "解析失败") {
		t.Fatalf("invalid JSON: %s / %s", a.detail.Peek(), a.notice.Peek())
	}
	checkReactive(t, tt)
}

func TestViewStartStopAndDevices(t *testing.T) {
	m := testManager(t, Config{Servers: map[string]ServerConfig{"a": {Name: "MQTT A", Host: "127.0.0.1", Port: freePort(t)}}})
	a := newApp(m, nil)
	tt := ui.NewTester(a.view, 1440, 900)
	defer tt.Close()
	click(t, tt, "启动 MQTT A")
	eventually(t, func() bool {
		tt.Advance(16 * time.Millisecond)
		return m.Snapshot()[0].State == stateRunning && !a.servers[0].busy.Peek()
	})
	c := mustConnect(t, m.servers["a"].config, "my-device", "", "", 4, nil)
	eventually(t, func() bool { tt.Advance(16 * time.Millisecond); return len(a.servers[0].data.Peek().Clients) == 1 })
	click(t, tt, "▸ 在线设备 (1)")
	if !tt.HasText("my-device") {
		t.Fatalf("device not visible: %q", tt.Texts())
	}
	if !tt.HasExactText("本机网卡：本机回环") || !tt.HasExactText("本地地址：127.0.0.1") {
		t.Fatalf("local connection interface not shown: %q", tt.Texts())
	}
	if err := c.publish("telemetry", `{"ok":true}`, 1, false); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { tt.Advance(16 * time.Millisecond); return a.nodes["topic:telemetry"] != nil })
	click(t, tt, "Topic telemetry")
	click(t, tt, "消息 1")
	click(t, tt, "停止 MQTT A")
	eventually(t, func() bool {
		tt.Advance(16 * time.Millisecond)
		return m.Snapshot()[0].State == stateStopped && !a.servers[0].busy.Peek()
	})
	if len(a.servers[0].data.Peek().Clients) != 0 || !strings.Contains(a.detail.Peek(), "true") {
		t.Fatal("stop did not clear devices and preserve detail")
	}
	checkReactive(t, tt)
}

func TestConfigErrorView(t *testing.T) {
	a := newApp(newManager(Config{}), fmt.Errorf("配置中存在重复端口"))
	tt := ui.NewTester(a.view, 1024, 700)
	defer tt.Close()
	if !tt.HasText("配置加载失败") || !tt.HasText("配置中存在重复端口") {
		t.Fatal("configuration error not shown")
	}
	checkReactive(t, tt)
}

func TestDeviceInterfaceReconnect(t *testing.T) {
	m := testManager(t, Config{Servers: map[string]ServerConfig{"a": {Name: "MQTT A", Port: 1883}}})
	a := newApp(m, nil)
	snapshot := m.Snapshot()
	snapshot[0].Clients = []ClientInfo{
		{ID: "wifi-device", Remote: "192.168.1.50:52341", Interface: InterfaceInfo{Name: "WLAN", Type: "Wi-Fi", LocalIP: "192.168.1.20"}},
		{ID: "wired-device", Remote: "192.168.2.50:52342", Interface: InterfaceInfo{Name: "以太网", Type: "有线网", LocalIP: "192.168.2.20"}},
	}
	a.apply(snapshot)
	tt := ui.NewTester(a.view, 1440, 900)
	defer tt.Close()
	click(t, tt, "▸ 在线设备 (2)")
	for _, text := range []string{"本机网卡：Wi-Fi · WLAN", "本机网卡：有线网 · 以太网", "本地地址：192.168.1.20", "本地地址：192.168.2.20"} {
		if !tt.HasExactText(text) {
			t.Fatalf("missing %q: %q", text, tt.Texts())
		}
	}
	if output := os.Getenv("MQTT_MONITOR_SCREENSHOT_DIR"); output != "" {
		if err := os.MkdirAll(output, 0755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(output, "device-interfaces.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	// A reconnect with the same ID must replace the visible adapter and address.
	snapshot[0].Clients = slices.Clone(snapshot[0].Clients)
	snapshot[0].Clients[0].Interface = InterfaceInfo{}
	snapshot[0].Clients[0].Remote = "10.0.0.50:60000"
	a.apply(snapshot)
	tt.Frame()
	if !tt.HasExactText("本机网卡：未知") || !tt.HasExactText("10.0.0.50:60000") || tt.HasExactText("本机网卡：Wi-Fi · WLAN") || tt.HasExactText("本地地址：192.168.1.20") {
		t.Fatalf("stale interface after reconnect: %q", tt.Texts())
	}
	click(t, tt, "▾ 在线设备 (2)")
	click(t, tt, "▸ 在线设备 (2)")
	checkReactive(t, tt)
}
