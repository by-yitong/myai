package main

import (
	"fmt"
	"os"

	"github.com/joho/godotenv"
)

const usage = `myai - 一只从互动里长出性格的自由 AI

用法:
  myai          进入聊天(输入 exit 或 Ctrl+D 会先睡前复盘再退出,Ctrl+C 直接退出)
  myai live     主体守护进程常驻:心跳 + 记忆 + 复盘;QQ 等渠道作为插件按配置自动挂载(Ctrl+C 退出)
  myai sleep    手动睡前复盘
  myai mirror   照镜子,修剪跑飞的自我倾向
  myai wake     主动开口(手动触发用;live 常驻时由心跳自动触发,无需再挂 cron)
  myai qq       已废弃:QQ 已并入 live,配置好 QQ_ 环境变量后运行 myai live
  myai --help   打印本说明

环境变量(.env):
  API_KEY           模型接口密钥
  BASE_URL          模型接口地址
  MODEL             模型名
  DB_PATH           数据库文件,默认 ./myai.db
  MEMORY_DIR        记忆目录,默认 ./memory
  QQ_APPID          QQ 机器人 AppID(QQ 开放平台申请);myai live 配置后自动挂载 QQ 渠道
  QQ_SECRET         QQ 机器人 AppSecret,与 QQ_APPID 一起决定 QQ 渠道是否挂载
  QQ_MASTER_OPENID  主人的用户 openid;留空时 QQ 渠道只把每条来信的 openid 打到 stderr,不回复、不调模型
  QQ_SANDBOX        可选,填 1 或 true 时走 QQ 沙箱环境
  HEARTBEAT_MINUTES  myai live 快心跳间隔(分钟),默认 15;到点找一次主动开口的机会,<=0 禁用(旧名 QQ_HEARTBEAT_MINUTES 仍兼容)
  REFLECT_MINUTES    myai live 慢心跳(念头复盘)间隔(分钟),默认 180;到点想一遍有没有话想说,<=0 禁用(旧名 QQ_REFLECT_MINUTES 仍兼容)
  VISION_MODEL      看图模型名;留空=不看图(QQ 收图只提示看不了),配了会逐张转成 [图片:描述]
  DRAW_MODEL        画图模型名;留空=回退 MODEL,走 BASE_URL 的 /images/generations
  MEME_DIR          表情包目录,默认 ./memes;meme_search/send_meme/draw 都在这里找图、存图
`

func main() {
	_ = godotenv.Load()
	if err := initStore(); err != nil {
		fmt.Fprintf(os.Stderr, "初始化数据库失败: %v\n", err)
		os.Exit(1)
	}
	if err := initMemory(); err != nil {
		fmt.Fprintf(os.Stderr, "初始化记忆目录失败: %v\n", err)
		os.Exit(1)
	}
	initLLM()

	args := os.Args[1:]
	switch {
	case len(args) == 0:
		runChat()
	case args[0] == "sleep":
		runSleep(latestSessionID())
	case args[0] == "mirror":
		runMirror()
	case args[0] == "wake":
		runWake()
	case args[0] == "live":
		runLive()
	case args[0] == "qq":
		printToStderr("qq 已成为 live 的渠道之一:配置好 QQ_ 环境变量后运行 myai live")
		os.Exit(1)
	case args[0] == "--help" || args[0] == "-h" || args[0] == "help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "未知命令: %s\n\n", args[0])
		fmt.Print(usage)
		os.Exit(1)
	}
}
