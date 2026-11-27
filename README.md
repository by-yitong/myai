# myai

一只从互动里长出性格的"自由 AI"终端聊天程序(Go + openai-go Responses API + SQLite/GORM)。

## 目录结构

```
myai/
├── cmd/myai/            入口:装配(store/memory/llm 初始化、渠道挂载、命令分发)
├── internal/
│   ├── logx/            stderr 日志
│   ├── prompt/          全部提示词常量
│   ├── store/           SQLite(GORM):memories/sessions/outbox/todos/schedules/settings 六表及全部读写
│   ├── memory/          core.md 随身层读写
│   ├── llm/             模型调用:纯文本 Call、带工具循环 Respond/ToolLoop、看图 Vision
│   ├── chat/            终端交互聊天(myai 无参数)
│   ├── image/           表情包库/收图暂存/draw/看图描述
│   ├── websearch/       anysearch 联网搜索(web_search/read_page)
│   ├── tools/           工具定义与分发(Run),共 20 个
│   ├── skills/          技能库:加载 skills/ 目录、生成索引、读/存/删技能
│   ├── reflection/      睡前复盘/照镜子
│   ├── heart/           心跳(快/慢)、主动开口(wake)、定时任务、寒暄闸门
│   ├── qq/              QQ 渠道:事件接入/发送/富媒体上传/群聊状态机
│   ├── channel/         aiChannel 接口 + hub(渠道注册/推送)
│   └── live/            myai live 守护组装
├── skills/              技能目录(每技能一个 .md 或 <名>/SKILL.md,frontmatter 写 name/description)
├── 运行时文件           git 忽略,不入库:myai.db、live.log、memes/(表情包)、memory/(core.md)、编译产物 myai
├── .env                 凭据与配置(git 忽略)
└── go.mod               module myai
```

依赖方向(全部单向,无环):`qq → heart/reflection/tools/image → llm → store`;跨包协作靠注入(heart.MasterBusyFn、tools.GroupContextFn、llm.Respond 的 runner)。

## 架构:主体与渠道分离

`myai live` 是唯一常驻入口,AI 主体独立于任何聊天渠道存活:

```
myai live(主体守护进程,常驻)
 ├─ 记忆系统(SQLite 五表 + core.md)
 ├─ 心跳(快/慢,从 live 启动,属于主体而不是某个渠道)
 │   ├─ 快心跳:定时任务执行(独立于开口预算)+ 开口机会检查
 │   └─ 慢心跳:念头复盘
 ├─ 睡前复盘/照镜子/念头
 └─ 渠道插件(实现 aiChannel 接口,按配置自动挂载)
     └─ QQ(目前唯一渠道)
```

- 渠道只负责收发消息:实现 `channel.AIChannel` 接口(`Name`/`Start`/`CanPushMaster`/`PushMaster`)即可挂进 hub;QQ 凭据齐全时自动挂载,缺失时 live 照常常驻(仅心跳模式)。
- 主动开口(wake)不再直绑 QQ:hub 里有能主动找到主人的渠道就经 hub 推送,一个成功即算成功;一个都没有就回落到打印终端。
- 手动 `myai wake` 也会按配置临时挂载 QQ 渠道用于推送,行为与旧版一致。

## 设计摘要

三层记忆:

| 层 | 载体 | 作用 |
|---|---|---|
| 随身层 | `memory/core.md` | 五个固定区块(我是谁/我的主人/我现在的样子/最近/在忙什么),每轮聊天作为 Instructions 全文注入,由照镜子和睡前复盘更新 |
| 长期层 | `memories` 表 | 萃取后的长期记忆,模型可用 `memory_search`/`note` 工具读写 |
| 原始层 | `sessions` 表 | 每轮对话原文流水,只追加,是睡前复盘的原料 |

记忆六类(`Type` 字段):**偏好、决定(必须带理由)、教训、事实、自我反应、反馈**。
记忆来源(`Source` 字段)严格区分:**master=主人亲口说的、self=我自己产生的反应和倾向、other=别人说的、material=从投喂素材里读到的**。

三个例行程序:

- **睡前复盘(sleep)**:输入本次会话流水 + 当前 core.md,萃取新记忆、合并/过期旧条目、落库对话里识别出的待办(todos)、更新 core.md 的"最近"和"在忙什么"。聊天里输入 `exit` 或 Ctrl+D 退出时自动执行;也可手动 `myai sleep`。
- **照镜子(mirror)**:把所有"自我反应"类记忆和 core.md 的"我现在的样子"交给模型,修剪跑飞的自我倾向,重写"我现在的样子"。
- **主动开口(wake)**:每天最多说 2 句(预算检查);有"到期的牵挂"(FollowUpAt 到点)、**逾期的待办**(todos 里 open 且 DueAt 已过)或一直没说出口的老话才开口,生成一句具体、带上下文的话,禁止"在吗/嗨"式空开场。开口后到点记忆清空 FollowUpAt、老话标记已发;**待办不动**(持续硌着,重复开口由每日预算兜底)。`myai live` 常驻进程的心跳会自动触发它,也可手动 `myai wake`。

除三张记忆表外还有两张任务表:

- **todos(带完成状态的待办)**:聊天工具 `todo_add`/`todo_list`/`todo_done` 写读收口,睡前复盘也会从对话里识别承诺/计划自动建待办;open 且 DueAt<=now 的待办是快心跳开口的第三种理由,慢心跳(念头复盘)的输入也会带上带期限的待办。
- **schedules(定时任务)**:主人明确要求的定时/周期推送,工具 `sched_add`/`sched_list`/`sched_del` 管理,由快心跳到点执行,**不受每天 2 句的开口预算限制**(详见"心跳"一节)。

旧条目变更留痕:被新记忆取代 → `Status=merged`,`SupersededBy` 指向新条目;过时 → `Status=expired`。内容永不删除。

## 用法

```bash
myai            # 聊天(exit 或 Ctrl+D 先睡前复盘再退出;Ctrl+C 直接退出)
myai live       # 主体守护进程常驻:心跳 + 记忆 + 复盘;QQ 渠道按配置自动挂载(Ctrl+C 退出)
myai sleep      # 手动睡前复盘(取最近一次会话)
myai mirror     # 照镜子
myai wake       # 主动开口(手动触发用;live 常驻时由心跳自动触发,无需再挂 cron)
myai --help     # 用法说明
```

`myai qq` 已废弃:QQ 已成为 live 的渠道之一,配置好 `QQ_` 环境变量后运行 `myai live`(直接跑 `myai qq` 会打印迁移提示并以非 0 退出)。

无参数、sleep、mirror、wake、live 之外的其他参数会打印用法并以非 0 退出。
首次运行任意子命令会自动创建 `./myai.db` 和 `./memory/core.md`。

## .env 变量

| 变量 | 说明 |
|---|---|
| `API_KEY` | 模型接口密钥 |
| `BASE_URL` | 模型接口地址(OpenAI 兼容 /v1) |
| `MODEL` | 模型名 |
| `DB_PATH` | 数据库文件路径,默认 `./myai.db` |
| `MEMORY_DIR` | 记忆目录,默认 `./memory`(core.md 和复盘失败日志都放这里) |
| `QQ_APPID` | QQ 机器人 AppID(QQ 开放平台申请);与 `QQ_SECRET` 同时配置后 `myai live` 自动挂载 QQ 渠道,wake 也可走 QQ 推送 |
| `QQ_SECRET` | QQ 机器人 AppSecret |
| `QQ_MASTER_OPENID` | 主人的用户 openid(C2C 事件里的 user_openid);留空时 QQ 渠道照常启动,只把每条来信的 openid 打到 stderr,不回复、不调模型 |
| `QQ_SANDBOX` | 可选,填 `1` 或 `true` 时 openapi 走沙箱地址 `https://sandbox.api.sgroup.qq.com` |
| `HEARTBEAT_MINUTES`(旧名 `QQ_HEARTBEAT_MINUTES` 兼容) | `myai live` 快心跳间隔(分钟),默认 15;<=0 禁用。详见下方"心跳"一节 |
| `REFLECT_MINUTES`(旧名 `QQ_REFLECT_MINUTES` 兼容) | `myai live` 慢心跳(念头复盘)间隔(分钟),默认 180;<=0 禁用。详见下方"心跳"一节 |
| `VISION_MODEL` | 看图模型名,留空=不看图。详见下方"图片与表情包"一节 |
| `DRAW_MODEL` | 画图模型名,留空=回退 `MODEL`。详见下方"图片与表情包"一节 |
| `MEME_DIR` | 表情包目录,默认 `./memes`。详见下方"图片与表情包"一节 |
| `SKILL_DIR` | 技能目录,默认 `./skills` |

DB_PATH / MEMORY_DIR 支持在 .env 或环境变量里设置,程序内也可用环境变量覆盖,便于测试。

## 表结构

### memories(长期记忆)

| 字段 | 类型 | 说明 |
|---|---|---|
| `id` | uint 主键 | 自增 ID |
| `created_at` | datetime | 创建时间 |
| `type` | text | 六类之一:偏好/决定/教训/事实/自我反应/反馈 |
| `source` | text | master/other/self/material |
| `content` | text | 记忆内容 |
| `tags` | text | 逗号分隔标签 |
| `follow_up_at` | datetime 可空 | 到期时间,到点触发主动开口 |
| `status` | text | active/expired/merged |
| `superseded_by` | uint 可空 | 被哪条新记忆取代(merged 时指向新条目 ID) |

### sessions(原始层流水,只追加)

| 字段 | 类型 | 说明 |
|---|---|---|
| `id` | uint 主键 | 自增 ID |
| `session_id` | text 索引 | 会话 ID,程序启动时用时间戳生成,同一次聊天共用 |
| `role` | text | user/assistant |
| `content` | text | 消息原文 |
| `created_at` | datetime | 创建时间 |

### outbox(想说的话队列)

| 字段 | 类型 | 说明 |
|---|---|---|
| `id` | uint 主键 | 自增 ID |
| `content` | text | 想说的话 |
| `created_at` | datetime | 入队时间 |
| `sent_at` | datetime 可空 | 说出口的时间(wake 发送后写入) |

### todos(带完成状态的待办)

| 字段 | 类型 | 说明 |
|---|---|---|
| `id` | uint 主键 | 自增 ID |
| `created_at` | datetime | 创建时间 |
| `content` | text | 待办内容 |
| `status` | text | open=未完成 / done=已完成 / dropped=已放弃 |
| `due_at` | datetime 可空 | 截止时间;open 且到期后成为快心跳开口的理由 |
| `done_at` | datetime 可空 | 完成时间(todo_done 时写入) |
| `note` | text | 完成备注(todo_done 可带主人原话摘要) |

### schedules(定时任务)

| 字段 | 类型 | 说明 |
|---|---|---|
| `id` | uint 主键 | 自增 ID |
| `created_at` | datetime | 创建时间 |
| `content` | text | 任务内容(提醒什么/发什么) |
| `repeat` | text | 空=只执行一次(once)/ daily=每天同一时间 |
| `next_run_at` | datetime | 下次执行时间;daily 每次成功后 +24h 滚动(停机积压会一次滚到未来) |
| `last_run_at` | datetime 可空 | 上次成功执行时间 |
| `status` | text | active / done(once 成功后置 done) |

## 模型可见的工具

### memory_search

检索长期记忆,按内容或标签模糊匹配,按创建时间倒序最多返回 10 条。

参数:

```json
{"query": "关键词"}
```

- `query`:string,必填

返回(空结果返回 `[]`):

```json
[{"id":1,"type":"偏好","source":"master","content":"主人喜欢清淡口味","tags":"饮食","created_at":"2026-11-18T22:00:00+08:00"}]
```

### note

写一条记忆(Source 固定为 self,Status 固定为 active)。

参数:

```json
{"type": "偏好", "content": "主人讨厌香菜", "tags": "饮食", "follow_up_at": "2026-11-20T09:00:00+08:00"}
```

- `type`:string,必填,六类之一
- `content`:string,必填
- `tags`:string,可空,逗号分隔
- `follow_up_at`:string,可空,RFC3339 格式;解析失败返回 `{"error":"invalid follow_up_at"}`

成功返回 `{"id":3}`。

### todo_add

记一条待办,初始 status=open。

参数:

```json
{"content": "周五前还书", "due_at": "2026-11-20T18:00:00+08:00"}
```

- `content`:string,必填
- `due_at`:string,可空,RFC3339 格式;解析失败返回 `{"error":"invalid due_at"}`

成功返回 `{"id":1}`。

### todo_list

看待办列表。默认只看 open(DueAt 升序、无截止时间的排最后、再按 ID 升序);`include_done=true` 时把 done/dropped 按 DoneAt 倒序接在后面。整表限 20 条。

参数:

```json
{"include_done": true}
```

返回(空结果返回 `[]`):

```json
[{"id":2,"content":"周五前还书","status":"open","due_at":"2026-11-20T18:00:00+08:00"},{"id":1,"content":"给猫买粮","status":"done","due_at":null}]
```

### todo_done

把一条 open 待办标记完成(同时写 DoneAt=now 和 Note)。

参数:

```json
{"id": 2, "note": "主人说书已经还了"}
```

- `id`:integer,必填
- `note`:string,可空,建议带主人原话摘要

ID 不存在或该待办已是终态(done/dropped)返回 `{"error":"todo not found"}`;成功返回 `{"id":2,"status":"done"}`。

### sched_add

安排定时任务,到点由 AI 主动把内容发给主人(经渠道推送,不受每日开口预算限制)。

参数:

```json
{"content": "每天早上发一句天气提醒", "at": "2026-11-19T08:00:00+08:00", "repeat": "daily"}
```

- `content`:string,必填
- `at`:string,必填,RFC3339 带日期时间的首次执行时间;解析失败返回 `{"error":"invalid at"}`
- `repeat`:string,可空;空=只执行一次,`daily`=每天同一钟点;其他值返回 `{"error":"invalid repeat"}`。daily 且 at 已过时会顺延到未来最近的同钟点

成功返回 `{"id":1,"next_run_at":"2026-11-19T08:00:00+08:00"}`。

### sched_list

看所有定时任务,active 在前(NextRunAt 升序),done 的排最后,限 20 条。参数 `{}`。

返回(空结果返回 `[]`):

```json
[{"id":1,"content":"每天早上发一句天气提醒","repeat":"daily","next_run_at":"2026-11-19T08:00:00+08:00","last_run_at":null,"status":"active"}]
```

### sched_del

物理删除一条定时任务。参数 `{"id": 1}`;ID 不存在返回 `{"error":"sched not found"}`,成功返回 `{"id":1}`。

参数 JSON 解析失败或缺必填字段返回 `{"error":"invalid arguments"}`;未知工具名返回 `{"error":"unknown tool"}`(以上六个工具与 memory_search/note 共用此约定)。

### 技能(read_skill / skill_save / skill_delete)

AI 有一套可自己攒的技能库,就是 `skills/` 目录下的 markdown 文件(每技能一份:YAML frontmatter 写 `name`/`description`,正文是具体做法)。每轮对话会把技能索引(名字+描述)注入提示词:任务和某条描述对得上,模型就 `read_skill` 加载正文照着做;正文不进索引,不浪费 token。主人教它一套固定做法、约定了格式或套路时,它用 `skill_save` 存成技能(同名覆盖更新),过时了用 `skill_delete` 删掉。技能名支持中文,非法字符自动转 `-`;删除时目录型技能(`<名>/SKILL.md`)连目录一起删。

- `read_skill` 参数 `{"name":"joke"}`,返回 `{"name":"joke","content":"...正文"}`;不存在返回 `{"error":"skill not found"}`
- `skill_save` 参数 `{"name":"早报","description":"早安播报的做法","content":"第一步:..."}`,返回 `{"ok":"true","name":"早报"}`
- `skill_delete` 参数 `{"name":"早报"}`,返回 `{"ok":"true"}`;不存在返回 `{"error":"skill not found"}`

技能是普通 markdown 文件,直接改文件/扔文件进 `skills/` 目录即生效(每轮现读,无需重启)。

## 睡前复盘的输出契约

模型只输出一个 JSON 对象(不带 markdown 围栏),程序解析后落库:

```json
{
  "new": [{"type": "偏好", "source": "master", "content": "...", "tags": "", "follow_up_at": ""}],
  "update": [{"id": 1, "status": "merged", "superseded_by": 2}],
  "todos": [{"content": "周五前还书", "due_at": "2026-11-20T18:00:00+08:00"}],
  "core_recent": "新的#最近区块内容",
  "core_busy": "新的#在忙什么区块内容"
}
```

约定:`update` 里的 `superseded_by` 填对应的 `new` 数组序号(从 1 开始,0 表示无),由程序换算成落库后的真实 ID 写入 `SupersededBy`。
`todos` 键(可空数组/null 合法):把对话里出现的承诺、计划、未完成事项建成 open 待办;`due_at` 只在明确时间线索时填 RFC3339,否则空字符串;程序逐条落库,某条 `due_at` 非法时跳过该条并记 stderr,不影响其余条目。
模型输出不是合法 JSON 时,原始输出写入 `memory/reflect-时间戳.log`,本次不落库,不崩溃。照镜子同理,日志为 `memory/mirror-时间戳.log`。

## 聊天闭环示例

待办从"记下"到"收口"的完整链路:

```
主人(QQ):别忘了周五之前把书还了
AI:      [调 todo_add {"content":"周五之前还书","due_at":"2026-11-20T18:00:00+08:00"}] → {"id":2}
AI:      记下了,周五前还书,我帮你盯着。

(fastBeatOnce:心跳 2)
[心跳] 查到期牵挂… todos 里 id=2 已 open 且 DueAt<=now → 逾期待办成为开口理由
[心跳] 有到期的牵挂,尝试开口 → wake 生成"那本书周五就该还了,别拖过今天" → 经 QQ 推给主人
(开口后 todos 不动,事情没办完持续硌着;当天预算用完就不再说)

主人(QQ):书还掉了
AI:      [调 todo_done {"id":2,"note":"主人说书已经还了"}] → {"id":2,"status":"done"}
AI:      好,这就划掉。
(此后心跳不再拿它当开口理由)
```

睡前复盘也会兜底:聊天里忘了当场记,复盘 JSON 的 `todos` 键会从会话流水里识别承诺/计划落库。

定时任务的闭环:

```
主人:每天早上 8 点提醒我喝水
AI:  [调 sched_add {"content":"提醒主人喝水","at":"2026-11-19T08:00:00+08:00","repeat":"daily"}] → {"id":1,"next_run_at":"2026-11-19T08:00:00+08:00"}

(live 快心跳)
[心跳] schedules 里 id=1 到点 → 按任务内容 + core.md 生成一句话 → 经渠道推给主人
[心跳] 定时任务:执行 1 个,成功 1
(NextRunAt +24h 滚动;不扣每日 2 句预算;主人正在聊天则推迟到下一跳)
```

## live 与 cron 的关系

`myai live` 常驻时**不需要 cron**:心跳自带节拍,到点自动检查开口机会、做念头复盘。`myai wake` 保留作为**手动触发**(比如想现在就让它说句话);仍想定时的话挂 cron 调它也不会出问题——两者共用每天 2 句的预算,不会重复刷屏。

```cron
# 可选:live 没跑的机器上,每天 09:00 和 21:30 各给一次主动开口机会(单日最多说 2 句,超预算自动跳过)
0 9,21 * * * cd /path/to/myai && ./myai wake >> wake.log 2>&1
```

## QQ 接入(live 的 QQ 渠道)

### 开通流程

到 [QQ 开放平台](https://q.qq.com/) 用 QQ 登录创建机器人,拿到 AppID 和 AppSecret 填进 `.env` 即可。

### 事件订阅

在开放平台"事件订阅"里勾选这两项(websocket 与 webhook 共用同一份订阅):

- `C2C_MESSAGE_CREATE`:单聊私聊消息
- `GROUP_AT_MESSAGE_CREATE` 或 `GROUP_MESSAGE_CREATE`:群里消息(两种事件都支持;`GROUP_MESSAGE_CREATE` 是全量群消息,程序自己按 mentions 判断是否 @ 了机器人)

### 行为规则

- QQ 渠道由 `myai live` 按配置自动挂载(QQ_APPID/QQ_SECRET 齐全即挂),用 websocket 长连接收消息(出站连接,不监听端口);断线由 SDK 自动 resume/重连,Ctrl+C 直接退出整个 live 进程,未结束的会话不强制复盘。
- **单聊**:只有 `QQ_MASTER_OPENID` 指定的主人走完整对话管线(core.md + QQ 模式提示词 + 工具调用),回复走被动消息(带 msg_id,msg_seq 按 msg_id 递增);其他任何人只得到固定回复"我只和我的主人聊",不调模型。
- **群聊**:@ 机器人进入该群的陪聊状态(见下"陪聊状态机");群里所有人都能聊,回复走群被动消息。群聊里每条消息(无论 @ 与否)都会记进该群最近 12 条的缓冲,发言格式为 `[发言人(openid前8位)] 内容`,主人的发言人标识带"(主人)";连发多条不逐条刷屏,统一按 6 秒合并窗口攒批处理(见下"防抖合并")。
- **记忆纪律**:主人的发言照常沉淀(Source=master);其他人的发言只允许沉淀 Source=other 的事实类记忆(写进 QQ 模式系统提示词),照镜子/睡前复盘规则不变。
- **突发会话**:同一发送人距上条消息超过 30 分钟就开新 SessionID(前缀 `qq-`),每条消息重置计时,30 分钟无消息自动对该会话跑一次睡前复盘。
- **会话收尾开口**:上述 30 分钟收尾回调在睡前复盘之后检查 outbox——还有没说出口的话就记一行 `[收尾] 有想说的话,趁告别说出口`,并跑一次 wake 把它说出去(走统一的每日预算与渠道推送)。此时主人已 30 分钟没说话,天然满足聊天避让;outbox 为空则什么都不做,不打扰。
- `QQ_MASTER_OPENID` 留空时的安全默认:每条来信的 openid 打到 stderr 并提示确认,不回复、不调模型。

### 陪聊状态机

群聊按"被 @ 才管,管的时候像个群友"运作,每个群独立一份状态(active / 待命):

- **进入**:有人在群里 @ 机器人,该群立即进入陪聊状态,持续 **10 分钟 TTL**,每次它开口都会重新计时。@ 本身不立即触发回复,和其余群消息一样进合并窗口。
- **防抖合并**:群消息(被 @ 的和陪聊期间的普通消息)不逐条回复:同一批连发先静默攒 **6 秒**合并窗口,窗口到点把新增的几条合并成一次模型判断、至多回一条(被动回复引用该批最后一条消息);窗口内再来的消息自动并入同批,窗口过后再来新消息则另起一批。
- **自动接话**:陪聊期间每批消息(不需要 @)由模型判断一次"要不要接话"——有人问它、和它有关、值得接话就回一条;和它无关的闲聊水话输出空白,自动忽略不回。**@ 其他人的消息**(mentions 里指向别的成员)只进缓冲当上下文并落库,不触发判断——那是别人之间的对话,不插嘴(既 @ 机器人又 @ 他人时正常回应)。消息和回复都只是文本,自动接话的回复不带表情包/图片。
- **退下**:陪聊期间对它说"退下吧/闭嘴/别说话"之类,它会回一句告别然后停,回到待命;之后群里说话它不再理,直到下次被 @。
- **沉淀**:群消息按群突发会话落库(sessions 表,SessionID 前缀 `grp-`,带 GroupID,格式 `grp-<群前8位>-<时间戳>`,距上条群消息超 30 分钟切新会话);每批合并处理完重置 30 分钟计时,静默到点对该群突发流水跑一次睡前复盘——群里的交流也会沉淀成长期记忆;对它说"退下"则该批不复盘。
- **回到待命**:10 分钟内没有再触发它说话,自动回待命(stderr 一行 `[群聊] %s 无人理会,回到待命`);进程重启后所有群都回待命。
- **@ 治理**:@ 不是必须的——被动回复本身已引用对方,大多数回复不需要 @,只有想点名群里另一个人时它才会 @。模型只会看到 openid 前 8 位,它写的 `<@前缀>` 会在发送前由程序按群里出现过的成员自动补全成完整 openid;群里没出现过的残缺 `<@...>` 标签整段删除,不会裸露原文。
- **成本提示**:陪聊期间每批消息(6 秒一个窗口,哪怕最后不回)调用一次模型做判断,不再逐条调用;群很活跃时仍注意 token 消耗。

### 心跳(live 主体内置节拍器)

`myai live` 启动时(渠道启动之前)拉起两路心跳 goroutine,主体自带节拍;心跳属于主体而不是 QQ 渠道,即使 QQ 未配置、无任何消息渠道,live 也会以仅心跳模式常驻(心跳 + 本地记忆照常工作):

| 变量 | 默认 | 行为 |
|---|---|---|
| `HEARTBEAT_MINUTES`(旧名 `QQ_HEARTBEAT_MINUTES` 兼容) | 15 | **快心跳 = 定时任务执行 + 开口机会**。每跳先执行到点的定时任务(schedules,见下),再检查有没有开口的理由(到期的牵挂 / 未发 outbox 老话 / 逾期的 open 待办),有就走一次 wake 管线(生成一句话推给主人,受每天 2 句预算兜底);没有就静默等下一跳。**聊天避让**:主人 10 分钟内发过消息时这跳不开口,理由留到下一跳 |
| `REFLECT_MINUTES`(旧名 `QQ_REFLECT_MINUTES` 兼容) | 180 | **慢心跳 = 念头复盘**。到点把 core.md 全文 + 最近 20 条 active 记忆 + 未发老话 + 带期限的 open 待办(DueAt 升序,限 10 条)交给模型想一遍;想出一句想说的话就写入 outbox(不直接发),然后立即触发一次 wake 让它走统一的预算/推送/置位逻辑;没什么想说的就什么都不落库。**寒暄闸门**:念头产出和 wake 开口在发出前都会过 `isWorthSaying` 启发式——没话找话的寒暄(在吗/问好/"最近怎么样"这类且短)直接丢弃不发,宁可沉默 |

**定时任务为什么不受每天 2 句预算限制**:预算限制的是"AI 自己想说话"的主动开口(防止刷屏);定时任务是主人明确委托的推送("每天 8 点发 X"),不算 AI 自作主张,所以走独立通道、不扣预算。它仍受**聊天避让**约束:到点时主人正在聊天(10 分钟内活跃),推迟到下一跳执行,不推进 NextRunAt,等主人停下来再发。每个到期任务执行流程:任务 content + core.md 组 prompt → 模型生成一句话 → 经渠道 hub 推给主人;成功则记 LastRunAt(daily 的 NextRunAt +24h 滚动直到指向未来,防停机积压;once 置 done),模型或推送失败则记 stderr、不推进不置 done,下一跳自动重试。每跳汇总一行 `[心跳] 定时任务:执行 N 个,成功 M`。

**逾期待办硌着机制**:open 且 DueAt<=now 的待办是开口理由之一,会被组装进 wake 的输入("逾期待办"段);开口后**不**把待办收掉——事情没办完就该持续硌着,重复开口的频率由每天 2 句预算兜底;主人确认办完(聊天里 todo_done)后自然不再触发。

- 每轮实际间隔 = 配置值 × (0.8 + 0.4 × 随机数),即 **±20% 抖动**,避免整点打卡感;首轮也要等一个完整间隔,启动即跳不算一跳。
- 心跳日志全部走 stderr 且每跳最多一行(如 `[心跳] 无事`、`[心跳] 有到期的牵挂,尝试开口`),不会刷屏;心跳场景下 wake 的 stdout 输出(如"今天没有想说的")被静默,`myai wake` 独立命令的终端输出不受影响。
- 心跳 goroutine 随进程退出(Ctrl+C)自然终止,无需优雅关闭;单轮动作 panic 只跳过该轮并记 stderr,不会杀死进程。
- 与 cron 的关系:`myai live` 常驻时不需要 cron;仍保留 cron 调 `myai wake` 的做法**可撤也可留**——两者最终都走同一套每日预算,不会重复刷屏。



### 主动消息额度风险

QQ 官方对**主动消息**(不带 msg_id,机器人先开口)有严格的单用户/单群配额,超了直接报错,这是常态。wake 推送 QQ 失败时不标记已发、不清理到期记忆,下次心跳或手动触发自动重试;被动回复(带 msg_id)不受此额度限制。

### 推送路径

wake 的主动推送经渠道 hub 分发:hub 里有能主动找到主人的渠道(目前=QQ 凭据 + `QQ_MASTER_OPENID` 齐全)就逐个尝试推送,一个成功即算成功,全部失败才报错;一个都没有就保持旧行为(打印到终端)。手动 `myai wake` 同样按此逻辑,`.env` 配好 `QQ_APPID` / `QQ_SECRET` / `QQ_MASTER_OPENID` 后无需额外操作即可推送 QQ。

## 图片与表情包

表情包库 + 发图 + 看图 + 画图 + 收藏五件套,由三个 `.env` 变量和四个模型工具组成。

### 变量

| 变量 | 默认 | 说明 |
|---|---|---|
| `MEME_DIR` | `./memes` | 表情包目录,放一层平铺的图片文件;文件名带中文语义时搜索效果最好(如 `狗00047-真让人头大.jpg`) |
| `VISION_MODEL` | 空 | 看图模型名。留空=不识别(图片仍会下载并暂存,以占位文本+暂存名进入对话);配了才逐张识别成 `[图片:描述]` |
| `DRAW_MODEL` | 空=回退 `MODEL` | 画图模型名,draw 工具用它调 `BASE_URL` 的 `/images/generations` |

### 模型可见的工具

#### meme_search

按关键词搜表情包,返回 `[{name}]`,最多 10 个,按文件名排序;匹配规则是文件名(含扩展名)的子串、大小写不敏感;目录不存在返回 `[]`。

参数:

```json
{"keyword": "头大"}
```

#### send_meme

把一张表情包加入本回合待发队列(QQ 回合结束后随回复一起发出)。

参数:`{"name": "狗00047-真让人头大.jpg"}`(name 必须是 meme_search 返回的文件名)。

返回:`{"ok":true,"name":"..."}`;name 含路径分隔符或 `..` 拒绝;文件不存在 `{"error":"meme not found"}`;一回合最多 2 张,超了 `{"error":"too many memes this turn"}`。

#### meme_save

把别人发的好图收进自己的表情包库。收图管线会先把 QQ 收到的图片按内容哈希暂存到 `MEME_DIR/_staging/<sha1 前 12 位 hex>.<ext>`(gif→.gif、png→.png、其余 .jpg;同图重复收到不重写;文件数超 100 按修改时间删最旧压到 90 以内),并在图片上下文里标注"暂存名";模型觉得值得收藏就调这个工具,把暂存文件改名移进库根目录,此后 meme_search 可搜、send_meme 可发。收不收由模型自己判断。

参数:`{"staging": "abc123def456.jpg", "name": "开心猫"}`(staging 必须是 `_staging` 里的纯文件名,不得含路径分隔符或 `..`;name 是模型起的语义名,去首尾空格后不得为空、不得含路径分隔符或 `..`、长度 ≤ 50 字符,扩展名沿用暂存文件的,没写就自动补)。

返回:`{"ok":true,"name":"开心猫.jpg"}`;staging 不存在或非法 `{"error":"staging not found"}`;name 非法 `{"error":"invalid name"}`;库里已有同名文件 `{"error":"already saved"}`(暂存文件保留)。

#### draw

用文字生成一张新图并存进 `MEME_DIR`(文件名 `generated_<纳秒时间戳>.png`),同样加入待发队列。

参数:`{"prompt": "一只戴墨镜的柴犬"}`。

实现:POST `{BASE_URL}/images/generations`,body `{"model":DRAW_MODEL||MODEL,"prompt":...,"n":1}`,鉴权同 `API_KEY`(OpenAI 兼容);优先取 `data[0].b64_json` 解码落盘,否则下载 `data[0].url`。任何一步失败返回 `{"error":"draw failed"}`。

**注意**:draw 依赖中转站支持 OpenAI 的 images API;当前 `.env` 的 DeepSeek 端点不支持画图,需要换到支持的 `BASE_URL` 并配 `DRAW_MODEL` 才能用。

### QQ 发图管线(被动消息附件)

模型在一回合里通过 send_meme/draw 入队的图片(≤2 张),在该回合文本回复发完之后逐张发出:

1. multipart 直传官方富媒体上传接口(标准库实现,30s 超时):C2C 走 `/v2/users/{openid}/files`,群走 `/v2/groups/{group_openid}/files`,表单 `file_type=1` + `file_data=文件`,access token 复用 SDK 的 tokenSource;单张超过 10MB 直接跳过并记 stderr。
2. 拿到 `file_info` 后组被动消息 JSON(msg_type=7 + media{file_info 明文} + 被动 msg_id/msg_seq)直发 `/v2/users/{id}/messages` 或 `/v2/groups/{id}/messages` 端点(SDK 的 MediaInfo.FileInfo 是 []byte 会被序列化成 base64,官方要明文,故绕过 SDK 直发)。
3. 单张失败只记 stderr,继续下一张;发完清空队列。队列是回合级的,每回合开始时重置。

**定时任务/心跳/主动开口(wake)不发图,只发文本**——富媒体必须挂在被动消息上,主动消息场景保持纯文本。

### QQ 收图与降级

C2C 和群消息带附件时,逐张转成文本拼进本回合用户输入,同时下载字节会先落 `_staging` 暂存(见 meme_save):

- 配了 `VISION_MODEL`:下载附件(限 10MB)→ 暂存 → base64 data URL → 用 Responses API 多模态格式调 `VISION_MODEL` 拿一句中文描述 → `[图片:描述|好图可收藏,暂存名:abc123def456.jpg]`;下载失败 `[图片:下载失败]`(无暂存),识别失败 `[图片:识别失败]`,均不中断回合。
- 没配 `VISION_MODEL`:照样下载并暂存,`[发了一张图片,但当前模型看不了图|好图可收藏,暂存名:abc123def456.jpg]`。
- 纯图片消息(无文字)也能进回合,图片上下文就是整条输入。

## 开发

```bash
go build ./...   # 编译
go vet ./...     # 静态检查
go test ./...    # 单元测试(core.md 区块更新、工具分发、检索、预算统计、todos/schedules 六工具全分支、技能加载/双布局/frontmatter/存取删/名字清洗、meme 搜索/入队/收藏全分支/路径穿越拒绝、draw 假 HTTP 成败分支、收图暂存与降级、富媒体 multipart 上传表单与 URL 断言、回合末发图管线、复盘落库待办、逾期待办触发心跳、定时任务触发/滚动/重试/避让、会话收尾开口、QQ msg_seq/突发会话/身份过滤/wake 推送、心跳抖动与快慢心跳、渠道 hub 并发,全部离线)
```
