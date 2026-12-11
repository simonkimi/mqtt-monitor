package main

import (
	"fmt"
	"sync/atomic"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	fill    = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0))
	panel   = s.Of(fill, s.Padding(16), s.Gap(12))
	heading = s.Of(s.FontSize(17), s.FontWeight(s.Bold))
	muted   = s.TextColor(s.Palette.TextMuted)
)

func (a *app) view() {
	c := ui.Current()
	done := make(chan struct{})
	ui.OnCleanup(func() { a.disposed.Store(true); close(done) })
	// Merge bursts and keep at most one pending UI update.
	var queued atomic.Bool
	go func() {
		for {
			select {
			case <-done:
				return
			case <-a.manager.updates:
			}
			timer := time.NewTimer(50 * time.Millisecond)
			select {
			case <-done:
				timer.Stop()
				return
			case <-timer.C:
			}
			if queued.CompareAndSwap(false, true) {
				c.Post(func() {
					queued.Store(false)
					if !a.disposed.Load() {
						a.apply(a.manager.Snapshot())
					}
				})
			}
		}
	}()
	ui.Column().Style(fill, s.Background(s.Palette.Background)).Children(func() {
		if a.configError != "" {
			ui.Column().Style(panel).Children(func() {
				ui.Text("配置加载失败").Style(heading)
				ui.Text(a.configError)
			})
			return
		}
		ui.SplitVerticalPercent(a.upperPercent, func() {
			ui.Split(a.sidebarWidth, a.servicesPane, func() {
				ui.Split(a.topicsWidth, a.topicsPane, a.historyPane).
					Limits(ui.SplitLimits{FirstMin: 180, SecondMin: 300}).Style(fill)
			}).Limits(ui.SplitLimits{FirstMin: 240, SecondMin: 500}).Style(fill)
		}, a.detailsPane).Limits(ui.SplitLimits{FirstMin: 280, SecondMin: 180}).Style(fill)
	})
}

func (a *app) servicesPane() {
	ui.Column().Style(panel).Children(func() {
		ui.Text("MQTT 服务").Style(heading)
		ui.ScrollView().Style(fill).Children(func() {
			ui.Column().Style(s.Gap(12), s.Width(s.Fill)).Children(func() {
				for _, server := range a.servers {
					a.serviceCard(server)
				}
			})
		})
	})
}

func (a *app) serviceCard(v *serverView) {
	ui.Column().Style(s.Padding(12), s.Gap(8), s.Width(s.Fill), s.Radius(8), s.BorderWidth(1),
		s.BorderColor(func() s.Color {
			if a.selected.Get() == v.id {
				return s.Palette.Accent
			}
			return s.Palette.Border
		})).Children(func() {
		ui.Button(v.name).Style(s.Width(s.Fill)).OnClick(func() { a.selectServer(v.id) })
		ui.Text(func() string { d := v.data.Get(); return fmt.Sprintf("%s  ·  %s", d.State, d.Address) }).Style(s.FontSize(12))
		ui.Text(func() string {
			d := v.data.Get()
			return fmt.Sprintf("TLS %s  /  认证 %s", onOff(d.TLS), onOff(d.Auth))
		}).Style(muted, s.FontSize(12))
		ui.Row().Style(s.Gap(8)).Children(func() {
			ui.Button("启动").Label("启动 " + v.name).Disabled(func() bool {
				d := v.data.Get()
				return v.busy.Get() || d.State == stateRunning || d.State == stateStarting || d.State == stateStopping
			}).OnClick(func() { a.operate(v, true) })
			ui.Button("停止").Label("停止 " + v.name).Disabled(func() bool {
				return v.busy.Get() || v.data.Get().State != stateRunning
			}).OnClick(func() { a.operate(v, false) })
		})
		ui.Show(func() bool { return v.data.Get().Error != "" }, func() {
			ui.Text(func() string { return v.data.Get().Error }).Style(s.FontSize(12), s.TextColor(s.Hex("#dc5555")))
		})
		ui.Button(func() string {
			arrow := "▸"
			if v.expanded.Get() {
				arrow = "▾"
			}
			return fmt.Sprintf("%s 在线设备 (%d)", arrow, len(v.data.Get().Clients))
		}).Style(s.Width(s.Fill)).OnClick(func() { v.expanded.Set(!v.expanded.Peek()) })
		ui.Show(v.expanded, func() {
			ui.Show(func() bool { return len(v.data.Get().Clients) == 0 }, func() { ui.Text("暂无连接设备").Style(muted, s.FontSize(12)) })
			// Recreate a row when the same client reconnects with new connection info.
			ui.For(func() []ClientInfo { return v.data.Get().Clients }, func(c ClientInfo) ClientInfo { return c }, func(c ClientInfo) {
				ui.Column().Style(s.Gap(3), s.Padding(6, 0)).Children(func() {
					ui.Text(c.ID).Style(s.FontWeight(s.Bold), s.FontSize(12))
					ui.Text(c.Remote).Style(muted, s.FontSize(12))
					ui.Text(c.Interface.Label()).Style(muted, s.FontSize(12))
					if c.Interface.LocalIP != "" {
						ui.Text("本地地址："+c.Interface.LocalIP).Style(muted, s.FontSize(12))
					}
					user := c.Username
					if user == "" {
						user = "匿名"
					}
					ui.Text(user+" · "+c.ConnectedAt.Format("15:04:05")).Style(muted, s.FontSize(12))
				})
			})
		})
	})
}

func (a *app) topicsPane() {
	ui.Column().Style(panel).Children(func() {
		ui.Text("Topic").Style(heading)
		ui.Show(func() bool { return len(a.roots.Get()) == 0 }, func() {
			ui.Text("暂无 Topic").Style(muted, s.FontSize(13))
		})
		ui.Tree(a.roots, func(n *topicNode) string { return n.key }, func(n *topicNode) []*topicNode { return n.kids.Get() }, func(n *topicNode, row ui.TreeRow) {
			row.Element().ContextMenu(func(menu *ui.Menu) {
				serverID := a.selected.Peek()
				menu.Item("清空").OnClick(func() { a.clearTopic(serverID, n.path) })
			})
			ui.Text(n.name).Style(s.Grow(1))
			ui.Textf("%d", n.count).Style(muted, s.FontSize(12))
		}).Expanded(a.expanded).Select(a.topicKey).RowHeight(34).RowLabel(func(n *topicNode) string { return "Topic " + n.path }).Style(fill).OnChange(a.chooseTopic)
	})
}

func (a *app) historyPane() {
	ui.Column().Style(panel).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(12)).Children(func() {
			ui.Text("消息历史").Style(heading, s.Grow(1))
			ui.Checkbox(a.followLatest, "跟随最新")
		})
		ui.Show(func() bool { return len(a.messages.Get()) == 0 }, func() { ui.Text("暂无消息").Style(muted) })
		table := ui.Table(a.messages, func(m *Message) uint64 { return m.ID }, []ui.TableColumn{
			{ID: "time", Title: "时间", Width: 108}, {ID: "client", Title: "Client ID", Width: 110},
			{ID: "qos", Title: "QoS", Width: 60}, {ID: "size", Title: "字节", Width: 60}, {ID: "payload", Title: "内容摘要", MinWidth: 120},
		}, func(m *Message, col int) {
			var text string
			switch col {
			case 0:
				text = m.ReceivedAt.Format("15:04:05.000")
			case 1:
				text = m.ClientID
			case 2:
				text = fmt.Sprint(m.QoS)
			case 3:
				text = fmt.Sprint(len(m.Payload))
			case 4:
				text = payloadPreview(m.Payload)
			}
			ui.Text(text).Style(s.FontSize(12), s.NoWrap(true))
		}).Select(a.messageID).RowHeight(34).RowLabel(func(m *Message) string { return fmt.Sprintf("消息 %d", m.ID) }).Style(fill)
		table.OnChange(a.showMessage)
		ui.Watch(func() *Message {
			messages := a.messages.Get()
			if !a.followLatest.Get() || len(messages) == 0 {
				return nil
			}
			return messages[len(messages)-1]
		}, func(latest, _ *Message) {
			if latest != nil {
				table.Rows.ScrollTo(len(a.messages.Peek())-1, s.End)
			}
		})
	})
}

func (a *app) detailsPane() {
	c := ui.Current()
	ui.Column().Style(panel).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(12)).Children(func() {
			ui.Text("消息详情").Style(heading, s.Grow(1))
			ui.Button("复制原文").Disabled(func() bool { return a.messageID.Get() == 0 }).OnClick(func() {
				if m := a.currentMessage(); m != nil {
					c.WriteClipboard(string(m.Payload))
				}
			})
		})
		ui.Show(func() bool { return a.metadata.Get() != "" }, func() {
			ui.Text(a.metadata).Style(muted, s.FontSize(12))
		})
		ui.Show(func() bool { return a.notice.Get() != "" }, func() {
			ui.Text(a.notice).Style(muted, s.FontSize(12))
		})
		ui.TextArea(a.detail).ReadOnly(true).Label("JSON 详情").Style(fill, s.Font("Consolas"), s.FontSize(13), s.NoWrap(true))
	})
}
