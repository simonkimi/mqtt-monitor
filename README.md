# MQTT Monitor

使用 MyGo 构建的原生 MQTT Broker 调试工具。一个窗口可管理多个完全独立的 Broker，支持 MQTT 3.1.1 / 5.0、TCP / TLS、多账号认证及 JSON 消息浏览。

## 运行

```powershell
go run .
# 或指定配置文件
go run . -config C:\path\config.yaml
# 打包原生应用
go tool mygo build
```

默认读取**当前工作目录**的 `config.yaml`。仓库中的示例可直接运行：界面分别点击 MQTT A 和 MQTT B 的“启动”，客户端连接本机 `1883` / `8883`。

| 服务 | 用户名 | 密码 |
| --- | --- | --- |
| MQTT A | device | password-a |
| MQTT A | another-device | another-password-a |
| MQTT B | device | password-b |

## YAML 配置

参考 [config.yaml](config.yaml)。`servers` 下每个键是独立服务 ID，可继续添加服务。各服务拥有自己的 Broker、账号表、TLS 证书、设备连接、订阅和消息历史；账号不会跨服务通用。

| 字段 | 默认值 / 行为 |
| --- | --- |
| `name` | 服务 ID |
| `host` | `0.0.0.0`，可设 `127.0.0.1` 或 IPv6 地址 |
| `port` | 必填，1–65535，各服务不能重复 |
| `history_limit` | 10000，每个服务保留最近消息总数 |
| `tls.enabled` | `false` |
| `tls.cert_file` / `tls.key_file` | TLS 开启时必填，PEM 格式；相对路径以配置文件所在目录为准 |
| `auth.enabled` | `false`；开启后只接受本服务 `users` 列表中的账号 |
| `auth.users` | 多组 `username` / `password`；同一服务用户名不能重复，账号密码不能为空 |

TLS 与认证可分别开启或关闭。示例默认关闭 TLS，因此不需要准备证书；启用某个服务的 TLS 时，为它单独配置证书与私钥。客户端需信任对应证书。当前为服务端 TLS，最低 TLS 1.2，不要求客户端证书。

配置变更后重启应用。每次打开应用，全部服务等待手动启动。端口被占用或证书加载失败会显示在对应服务，修复后可再次点击启动。停止后关闭该服务的连接和 Broker 会话，保留窗口内历史；再次启动时客户端需重新连接和订阅。

## 浏览消息

1. 左侧选择服务，可展开它的在线设备。
2. 中间按 `/` 展开 Topic 分组，点击实际 Topic 查看它自身的历史，不合并子 Topic。
3. 右侧点击消息，下方显示元信息和格式化 JSON；“复制原文”复制原始 payload。

在线设备显示远端地址、本机网卡和本地地址。网卡按连接的本地 IP 精确匹配；Windows 使用系统接口类型区分 Wi-Fi、有线网、虚拟网卡和隧道 / VPN，本机连接显示“本机回环”。无法匹配或读取类型时显示“未知”；其他平台目前仅显示网卡名称和本地地址，类型显示“未知”。这是服务端本地 IP 所属的网卡，不代表远端设备自身使用 Wi-Fi 还是网线，也不追踪跨路由、VPN 或代理之前的网络路径。

右键点击 Topic 节点，选择“清空”，可清除当前服务中该 Topic 及其所有子 Topic 的历史消息；清空后的节点会从树中移除，新消息到达后重新出现。

历史按接收顺序向下追加，包含无订阅者时收到的发布消息。上方的“跟随最新”默认勾选，新消息到达后自动滚动到底部；取消勾选可停留查看旧消息，重新勾选立即回到底部。新消息不会改变当前选择。超出该服务 `history_limit` 后淘汰最旧记录，清理不再有历史的 Topic；所选记录淘汰时清空详情。消息只保存在内存，退出程序后清空。JSON 格式化不转换数字，保留大整数；非法 JSON 显示原文与解析错误。

## 检查

```powershell
$env:CGO_ENABLED = '0'
go test ./...
go tool mygo vet .
# Go race 检查需要 CGO 和可用的 C 编译器
$env:CGO_ENABLED = '1'
go test -race ./...
```
