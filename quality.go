package main

import (
	"fmt"
	"slices"
	"strings"
)

// Two hour buckets provide context, never authority to change a route.
func diagnoseQuality(h *telemetryHistory, now int64, names map[string]string) []string {
	recent := newWindow()
	for i := 0; i < 2; i++ {
		b := h.Hours[hourStart(now)-int64(i*3600)]
		for k, v := range b.Services {
			countInto(recent.Services, k, v)
		}
		for k, v := range b.Nodes {
			countInto(recent.Nodes, names[k], v)
		}
		for k, v := range b.Interfaces {
			recent.Interfaces[k] = sumNIC(recent.Interfaces[k], v)
		}
	}
	var notes []string
	for id, c := range recent.Interfaces {
		if errors := c.RxErrors + c.TxErrors; errors > 0 {
			notes = append(notes, fmt.Sprintf("%s 新增 %d 个收发错误，请核对网线和端口协商。", id, errors))
		}
		if drops := c.RxDrops + c.TxDrops; drops > 0 {
			notes = append(notes, fmt.Sprintf("%s 累计丢弃 %d 个包，需结合接口负载判断。", id, drops))
		}
	}
	for name, v := range recent.Services {
		if v.Reasons["region"] > 0 {
			notes = append(notes, fmt.Sprintf("%s 有 %d 次公开探测提示地区限制，登录资格待验证。", name, v.Reasons["region"]))
		}
		if v.Reasons["dns"] >= 2 {
			notes = append(notes, name+" 多次解析异常，优先核对 DNS 分层检查。")
		}
		if v.Reasons["service"] >= 2 && v.Passed*10 < v.Probes*9 {
			notes = append(notes, name+" 的服务响应多次不符合预期，检查服务状态及验证页面。")
		}
	}
	for name, v := range recent.Nodes {
		var clues []string
		if v.Dials >= 10 && v.Connected*10 < v.Dials*9 {
			clues = append(clues, fmt.Sprintf("建连 %d/%d", v.Connected, v.Dials))
		}
		if v.Probes >= 5 && v.Timeouts*5 >= v.Probes {
			clues = append(clues, fmt.Sprintf("超时 %d/%d", v.Timeouts, v.Probes))
		}
		if v.TLSCount >= 5 && v.TLSms >= 1500*v.TLSCount {
			clues = append(clues, fmt.Sprintf("平均 TLS 握手 %d ms", v.TLSms/v.TLSCount))
		}
		if v.Reasons["proxy"] >= 2 {
			clues = append(clues, "多次代理连接失败")
		}
		if v.Reasons["network"] >= 2 {
			clues = append(clues, "多次网络或 TLS 异常")
		}
		if len(clues) > 0 {
			notes = append(notes, name+" · "+strings.Join(clues, "，"))
		}
	}
	slices.Sort(notes)
	return notes
}
