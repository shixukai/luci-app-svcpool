# luci-app-svcpool · 服务节点管理

在 OpenWrt 的 LuCI 中为不同服务选择主节点和备用节点。插件读取 PassWall 生成的 HAProxy 权重，按服务检测可用性，并尽量让同一设备的同一服务使用固定出口。

**适用范围**　本项目依赖特定的 PassWall 和 IPv6 转发环境。仓库提供 Go 源码、LuCI 页面、procd 服务、nftables 脚本和示例配置。请先核对第 2 节，再考虑部署。仓库不包含代理订阅、真实节点配置、IPv6 配套服务或预编译安装包。

## 1. 使用规则

打开 **服务 → 服务节点管理**，选择已有服务，或输入名称后点击「新增规则」。每行填写一个域名，勾选节点后点击「保存全部规则」。保存通常在约 10 秒内生效，首次健康检测需要额外时间。

| 节点选择 | 新连接如何分配 |
| --- | --- |
| 仅主节点 | 在选中且健康的主节点中按权重分配 |
| 主节点和备用节点 | 所选主节点全部确认不可用后，才使用选中的健康备用节点。主节点恢复后，新连接回主 |
| 仅备用节点 | 确认后直接在选中的健康备用节点中按权重分配，消耗备用额度 |

- 新规则默认不勾选备用。插件只探测明确选用的备用线路，探测本身有少量流量开销。其他程序的探测和流量独立计算。
- 若主节点仍在预热或其标识从节点表中消失，插件不会据此启用备用。没有合格出口时，已接管且命中规则的新连接会失败。停用插件或进入旁路时，流量由原路由处理。
- 权重作用于新会话，无法保证传输字节数的比例。默认会话空闲时间为 30 分钟。编辑规则不会断开已经建立的连接。
- `example.org` 匹配根域，`*.example.org` 匹配其子域。需要两者时分两行填写。不同规则的匹配范围不能重叠。
- 内置 Gemini、Antigravity、ChatGPT、Claude、GitHub 和 X。示例域名只作起点。内置服务使用固定的公开探测地址，自定义规则共用 HTTPS 连通性检测。探测无法验证账号权限、登录后的地区资格或业务请求是否成功。

## 2. 运行前提

插件只对已经进入指定转发路径、且能从 TLS ClientHello 识别服务器名称的 TCP 443 连接应用域名规则。添加域名不会自动把直连流量纳入 PassWall。QUIC、隐藏服务器名称的连接及其他端口不在这套域名匹配范围内。

| 组件 | 当前实现要求 |
| --- | --- |
| OpenWrt | Linux、procd、nftables、ip、LuCI Lua 兼容层及 nixio、luci.jsonc，局域网接口为 `br-lan` |
| HAProxy | `/tmp/etc/passwall/haproxy/config.cfg` 中名为 `1181` 的段，使用 `M数字-端点` 和带 `backup` 标志的 `B数字-端点`。每条线路对应本机 2xxx 端口的 SOCKS5 服务。格式示例见 [测试样例](testdata/haproxy.cfg) |
| IPv4 | `inet passwall PSW_NAT` 中有 `psw_black`、`psw_black_static`、`psw_gfw` 集合对应的 1041 重定向，默认 SOCKS5 出口为 `127.0.0.1:12461` |
| IPv6 | 需要外部组件生成 `/etc/pw-login6/config.json`，其 `route.rules` 中至少有一个有效的 `override_address`，并在 `inet pw_login6` 表中提供 IPv6 地址集合 `targets` 和 `pre` 链中到 16461 的转发规则 |
| 本插件 | 本地 TCP 17645 端口可用。为此端口保留防火墙访问限制，避免向外网开放 |

缺少 HAProxy 节点或 IPv6 配套配置时，进程启动检查会失败。若本机布局不同，请先对照 [节点解析](backup.go)、[转发逻辑](main.go) 和 [防火墙脚本](pkg/etc/svcpool/guard) 适配。

## 3. 构建与验证

在 Linux 上使用 Go 1.23.4 或兼容版本、GNU Make 和 GNU coreutils。默认目标为 Linux amd64。

```sh
make test
make stage
build/pool build/rootfs/etc/svcpool/config.json
```

`make test` 包括竞态检测，需要本机 C 编译器。最后一行只检查配置格式，须在能运行目标程序的机器上执行。`make stage` 要求 `build/rootfs` 尚不存在，生成的目录不包含启用标记。仅编译可运行 `make build`，其他架构可指定 `GOARCH`，须自行验证目标平台的透明转发支持。

可选测试使用合成节点、模拟界面数据和本地 SOCKS 服务。

```sh
make test-ui
make test-net
```

界面测试需要 Python 3 和 Chrome 或 Chromium。网络测试请以普通用户运行，需 sudo、unshare、runuser、ip 和 nft。脚本在独立网络命名空间中验证 IPv4、IPv6、主备切换及规则清理。

## 4. 部署和停用

1. 先备份已有配置，确认第 2 节的依赖。仅在兼容的测试环境中将 `build/rootfs/` 下的文件按原路径安装，属主设为 root，配置权限保持 0600。升级时保留自己的配置，避免覆盖。
2. 在路由器上运行 `/etc/svcpool/pool /etc/svcpool/config.json` 校验格式，再运行 `/etc/init.d/svcpool start`。启动后插件会进行健康探测。首次启动前确认示例规则符合需求。
3. 在 LuCI 中确认节点角色、权重、规则和健康状态，保存选用的节点。示例配置首次使用时纳入所有主节点，备用默认关闭。确认无误后用 `touch /etc/svcpool/live` 允许接管，检查 `/tmp/svcpool/mode` 是否变为 `active`。需要开机启动时再执行 `/etc/init.d/svcpool enable`。
4. 需要停用时运行 `/etc/svcpool/rollback`。脚本会移除启用标记、关闭自启、停止服务并清理插件转发规则。恢复旧版程序或配置仍需使用自己的备份。

请勿提交运行配置、订阅、节点标识、状态快照、日志和备份。公开问题报告请使用虚构端点和可复现步骤。
