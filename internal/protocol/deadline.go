package protocol

import "time"

const (
	// minFrameWriteDeadline 是常规帧的下限。小帧（ping/pong、exec.exit）
	// 在健康链路上是毫秒级，10 秒足够发现真正的死连接。
	minFrameWriteDeadline = 10 * time.Second

	// slowLinkBytesPerSecond 是写超时估算用的保守带宽：20 KiB/s，比任务书
	// 里 TeleAgent 云电脑实测的约 50 KB/s 出站再慢一倍多。按这个速度给
	// 大帧留出写完的时间，而不是把正常慢链路误判成死连接。
	slowLinkBytesPerSecond = 20 << 10

	// frameWriteSlack 是估算之外的固定余量，覆盖 TCP 重传、TLS/WS 头开销
	// 和调度抖动。
	frameWriteSlack = 5 * time.Second
)

// WriteDeadlineForFrame 按帧大小估算一次 WebSocket 写超时：
//
//	deadline = max(10s, len(frame)/20KiB/s + 5s)
//
// 这里按 20 KiB/s 的极慢链路反推，而不是对所有帧一律放宽：64 KiB 的
// exec.data 帧（base64 后约 85 KiB）在 20 KiB/s 下约 4.3 秒，仍在 10 秒
// 下限内；只有真正的大帧才会拿到更长的 deadline。帧本身受 8 MiB 的
// SetReadLimit 约束，因此结果有界，不会无限增长。
//
// 两端（hub.Conn.send / node.session.send）必须使用同一套估算，否则一侧
// 先超时仍会把连接判死。
func WriteDeadlineForFrame(frameLen int) time.Duration {
	if frameLen < 0 {
		frameLen = 0
	}
	// 向上取整，避免大帧少算不到 1 秒的传输时间。
	secs := (int64(frameLen) + slowLinkBytesPerSecond - 1) / slowLinkBytesPerSecond
	d := frameWriteSlack + time.Duration(secs)*time.Second
	if d < minFrameWriteDeadline {
		return minFrameWriteDeadline
	}
	return d
}
