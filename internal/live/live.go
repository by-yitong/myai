package live

import (
	"os"
	"os/signal"

	"myai/internal/channel"
	"myai/internal/heart"
	"myai/internal/logx"
)

var (
	liveStartChannels = startChannels
	liveWaitInterrupt = waitLiveInterrupt
)

func Run() {
	heart.StartBeats()
	liveStartChannels(channel.List())
	liveWaitInterrupt()
}

func startChannels(channels []channel.AIChannel) {
	if len(channels) == 0 {
		logx.PrintToStderr("无任何消息渠道,仅心跳模式:心跳与本地记忆照常工作")
		return
	}
	for _, ch := range channels {
		if err := ch.Start(); err != nil {
			logx.PrintToStderr("渠道 %s 启动失败: %v", ch.Name(), err)
		}
	}
}

func waitLiveInterrupt() {
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	<-interrupt
	logx.PrintToStderr("myai live 退出,未结束的突发会话不强制复盘")
	os.Exit(0)
}
