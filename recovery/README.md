# 固件升级与恢复

本流程针对使用 apk 的 OpenWrt 和本仓库配套的四项服务。Git 保存通用代码。路由器的私有备份保存实际配置、程序、启用标记、LuCI 文件和自启动链接。恢复依赖两者以及兼容的固件和软件包。备份含认证信息，请离线加密保管，切勿上传。

## 升级前

先在可通过有线或控制台维护的环境操作。在仓库根目录运行以下命令，替换 SSH 别名和备份路径。首次连接前核验设备身份。

```sh
router=router-alias
```

将清单和检查脚本送往路由器。脚本适用于已安装全部四项服务的设备，已有同名清单内容不同时会停止。启动序号变化后应按设备实际链接调整清单。

```sh
ssh "$router" 'umask 077; cat > /tmp/svcpool-prepare.sh' < recovery/prepare.sh
ssh "$router" 'sh /tmp/svcpool-prepare.sh' < recovery/svcpool.keep
sh recovery/backup.sh "$router" "$HOME/openwrt-$(date +%Y%m%d-%H%M%S)"
```

确认两项校验都通过。升级前再备份一次。用 packages.txt 核对新镜像内的 PassWall、HAProxy、sing-box、SmartDNS、ChinaDNS-NG、dnsmasq-full、WireGuard、nftables、LuCI Lua 兼容层、curl 和其他依赖。包清单不包含安装包。自定义二进制需另留兼容构建。跨架构、分区布局变化或大版本升级前先验证迁移方案。

## 恢复

1. 同平台兼容固件升级时选择保留配置。系统通过 /lib/upgrade/keep.d/svcpool 收集文件。全盘重写镜像不会自动使用该清单。
2. 全新安装时先准备兼容软件包。进入私有备份目录执行 `shasum -a 256 -c SHA256SUMS`。核对 files.txt 后，仅在兼容的同设备上通过 LuCI 的系统备份恢复功能导入 openwrt.tar.gz。此操作会替换网络和登录配置，可能中断远程连接。跨版本迁移时按文件选择性恢复。
3. 检查服务启动链接和权限。缺失时对相应服务执行 `/etc/init.d/服务名 enable` 并在依赖就绪后启动。确认 PassWall 已生成 HAProxy 配置，检查 SmartDNS 和 sing-box 的版本与参数。恢复前备份当前状态。
4. 在路由器执行以下只读检查。双栈正常时 mode 应为 active，IPv4 单栈可能显示 ipv4-only。核对 WG 规则的来源限定和新连接计数，测试 LAN、VPN、DNS 及 LuCI。

```sh
for s in pw-dns-ha pw-login6 ceac-route svcpool; do
  /etc/init.d/$s enabled && /etc/init.d/$s status
done
cat /tmp/svcpool/mode
nft list chain inet passwall PSW_NAT | grep svcpool
nft list table inet svc_guard
nft list chain inet pw_login6 pre
```

## 从源码重建

构建机需安装 patch、Go 和 GNU Make。在干净构建目录中运行 `make stage WG_IPV4=192.0.2.10`，将示例地址换为实际客户端 IPv4。只接管 wg 接口上该地址发往既有代理集合的 TCP 443。省略 WG_IPV4 时仅接管 LAN。不要用示例配置覆盖实际配置。仅重建脚本可运行 `sh recovery/render-guard.sh 192.0.2.10 > build/guard`，需先创建 build 目录。执行 `sh tests/recovery.sh` 验证模板。

optional 下的 DNS 和 IPv6 辅助脚本依赖特定的 PassWall 文件布局和端口，未默认启用。需要时按相对路径安装，init.d 文件使用 0755，其余文件使用 0600，属主 root。需从私有备份恢复 /etc/pw-login6/config.json、rules.nft、/etc/dnsmasq.conf 和实际 UCI 配置。临时连接、计数器和 /tmp 下的亲和状态不随备份迁移。
