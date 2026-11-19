package main

import (
	"os"
	"os/signal"
)

var (
	liveStartChannels = startChannels
	liveWaitInterrupt = waitLiveInterrupt
)

func runLive() {
	if !mountQQChannel() {
		printToStderr("QQ 渠道未配置(缺 QQ_APPID/QQ_SECRET),跳过")
	}
	startHeartbeats()
	liveStartChannels(hub.list())
	liveWaitInterrupt()
}

func startChannels(channels []aiChannel) {
	if len(channels) == 0 {
		printToStderr("无任何消息渠道,仅心跳模式:心跳与本地记忆照常工作")
		return
	}
	for _, ch := range channels {
		if err := ch.start(); err != nil {
			printToStderr("渠道 %s 启动失败: %v", ch.name(), err)
		}
	}
}

func waitLiveInterrupt() {
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	<-interrupt
	printToStderr("myai live 退出,未结束的突发会话不强制复盘")
	os.Exit(0)
}
