package main

import (
	"context"
	"log"
	"strings"
	"time"

	"talon/internal/config"
	"talon/internal/executor"
	"talon/internal/protocol"
	"talon/internal/tray"
	"talon/internal/updatefeed"
)

// autoUpdateCheckDelay is the documented wait after node startup before the
// one-shot update check runs. It never blocks the connection and never installs
// anything: an available update is only logged and shown in the tray.
const autoUpdateCheckDelay = 30 * time.Second

// autoCheckUpdate performs the startup auto-check asynchronously.
func autoCheckUpdate(ctx context.Context, dataDir string, startup config.Values, store *tray.Store) {
	timer := time.NewTimer(autoUpdateCheckDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
	}

	values := startup
	if latest, err := config.Load(dataDir); err == nil {
		values = latest
	}
	if !values.AutoCheckUpdate {
		return
	}
	proxy := executor.ResolveEnsureProxy(values.BrowserProxy)
	client, err := executor.NewEnsureHTTPClient(proxy, 20*time.Second)
	if err != nil {
		log.Printf("talon node: 自动检查更新失败：%v", err)
		return
	}
	channel := values.EffectiveUpdateChannel()
	mirror := updatefeed.Normalize(values.UpdateMirror)
	var checked *updateCheck
	var failures []string
	for _, name := range []string{mirror, updatefeed.Other(mirror)} {
		source, ok := updatefeed.Sources[name]
		if !ok {
			continue
		}
		base, err := updatefeed.ResolveBase(ctx, client, source)
		if err != nil {
			failures = append(failures, name+": "+err.Error())
			continue
		}
		info, err := checkForUpdate(ctx, client, base, protocol.Version, channel)
		if err != nil {
			failures = append(failures, name+": "+err.Error())
			continue
		}
		info.Source = name
		checked = &info
		break
	}
	if checked == nil {
		if ctx.Err() != nil {
			return
		}
		if len(failures) == 0 {
			failures = append(failures, "未知错误")
		}
		log.Printf("talon node: 自动检查更新失败（渠道 %s）：%s", channel, strings.Join(failures, "；"))
		return
	}
	if checked.Available {
		hint := "发现新版本 v" + strings.TrimPrefix(checked.Latest, "v")
		log.Printf("talon node: 自动检查更新：发现新版本 v%s（当前 v%s，渠道 %s，源 %s）；仅提示，不自动安装",
			strings.TrimPrefix(checked.Latest, "v"), protocol.Version, channel, checked.Source)
		if store != nil {
			store.Update(func(v *tray.View) {
				v.UpdateNotice = hint
			})
		}
		return
	}
	log.Printf("talon node: 自动检查更新：%s（渠道 %s，源 %s）", checked.Message, channel, checked.Source)
}
