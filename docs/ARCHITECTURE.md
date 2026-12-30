# danmaku-tool 架构设计文档

## 1. 设计理念

`danmaku-tool` 定位为轻量级、高并发、低内存占用的无状态弹幕抓取与 DanDanPlay 兼容后端服务，核心设计遵循以下原则：

- **无状态实时映射（Stateless Real-Time）**：服务端默认不落盘弹幕内容，仅维护全局数字 ID 与各平台 `(platform, seasonID, episodeID)` 的轻量级映射关系（退出时以 `gob + gzip` 原子持久化为 `data.gob.gz`），弹幕数据按需实时拉取并结合内存缓存加速。
- **插件工厂注册 + 核心骨架显式装配**：
  - **可扩展插件**（视频平台 `internal/platform/*`、元数据提供商 `internal/metadata/*`）采用类似 Go 标准库 `database/sql` 的工厂注册模式（`danmaku.RegisterPlatformFactory` / `danmaku.RegisterMetadataFactory`），接入新平台只需实现接口并增加一行 blank import。
  - **固定核心骨架**（`Config -> Manager -> OpenCC -> SourceMode -> Cache -> Cron -> Handler`）由 `internal/app` 显式构造和编排，无全局可变单例、无魔数初始化优先级，生命周期清晰且全模块可独立单测。
- **全链路 Context 传播与背压控制**：HTTP 请求超时与客户端断连通过 `context.Context` 贯穿 API -> Service -> Manager -> Worker Pool -> 上游 HTTP 请求，避免无效上游抓取；同一缓存键的并发击穿通过 `singleflight` + 有界等待队列（默认上限 10）进行背压保护。

---

## 2. 模块分层与依赖图

```mermaid
flowchart TB
    CMD["cmd/\n(CLI & HTTP Server 入口)"] --> APP["internal/app\n(应用装配 & 生命周期管理)"]

    APP --> CFG["internal/config\n(YAML 配置 & O(1) 索引)"]
    APP --> MGR["internal/danmaku\n(Manager / WorkerPool / Serializer / Match)"]
    APP --> SVC["internal/service\n(RealTime / File 模式 & 原子 OpenCC)"]
    APP --> API["internal/api/dandan\n(路由 / Token 鉴权 / Singleflight 缓存)"]

    API --> SVC
    API --> WEB["internal/web\n(HTTP 响应 & Body 上下文复用)"]
    SVC --> MGR
    MGR --> PLAT["internal/platform/*\n(bilibili / tencent / youku / iqiyi)"]
    MGR --> META["internal/metadata/*\n(emby)"]

    PLAT --> UTILS["internal/utils\n(并发安全日志 / HTTP Body 复用)"]
    META --> UTILS
    SVC --> UTILS
```

### 各包职责说明

| 目录 | 职责 |
| :--- | :--- |
| `cmd/` | Cobra 命令定义（`server` / `scrape` / `version`）、信号监听（`signal.NotifyContext`）、HTTP Server 启动与请求日志中间件。 |
| `internal/app/` | 统一管理 CLI 与 Server 两种运行模式的初始化、受管异步任务（OpenCC 字典加载、Emby 连通性检查）、Cron 调度及优雅关闭顺序。 |
| `internal/config/` | 配置读取（CLI 参数 -> 环境变量 -> `~/.config/danmaku-tool/config.yaml` -> 可执行文件目录回退）及 O(1) 平台/Token/匹配规则索引。 |
| `internal/danmaku/` | 核心领域模型、并发安全 `Manager`、泛型并发分片抓取池 `FetchSegments`、调优 `http.Transport` 连接池、多平台搜索聚合与匹配、流式原子 XML/ASS 序列化器。 |
| `internal/platform/*` | 各视频平台抓取器实现，内部使用原子指针管理定时刷新的 Token/WBI Key，通过 `init()` 注册工厂函数。 |
| `internal/metadata/*` | 媒体库元数据提供商（当前为 Emby），用于补全精准年份及 `rematch` 多剧集映射。 |
| `internal/service/` | DanDanPlay API 业务实现（`real_time` 与 `file` 两种模式）、ID 双向映射及原子持久化、并发简繁转换（OpenCC）。 |
| `internal/api/dandan/` | DanDanPlay 兼容 REST 接口、Token O(1) 校验、Ristretto 内存缓存与 `singleflight` 并发合并中间件。 |
| `internal/web/` | 通用 HTTP JSON 编解码、响应状态码记录器（实现 `Unwrap()`）及上下文 Body 传递工具。 |
| `internal/utils/` | 基于 `log/slog` 的并发安全日志（未启用级别零分配）、预编译正则工具及 HTTP Keep-Alive Body Drain 工具。 |

---

## 3. 核心请求链路与并发模型

### 3.1 DanDanPlay API 请求链路

```mermaid
sequenceDiagram
    participant Client as 播放器客户端
    participant MW as Chi Middlewares<br/>(RealIP / Logger / Timeout / Compress / Auth)
    participant Cache as DanmakuCache<br/>(Ristretto + Singleflight)
    participant Svc as Service<br/>(RealTime / File)
    participant Mgr as danmaku.Manager
    participant Plat as Platform Scrapers

    Client->>MW: GET /api/v1/{token}/comment/{id}
    MW->>Cache: 校验 Token & 透传 r.Context()
    alt Ristretto 缓存命中
        Cache-->>Client: 200 OK (Cache-Control: max-age=...)
    else 缓存未命中
        Cache->>Cache: acquireWaiter(key) (超上限返回 429)
        Cache->>Svc: singleflight.DoChan(key) (仅 leader 执行)
        Svc->>Mgr: decodeGlobalID -> GetScraper
        Mgr->>Plat: FetchSegments(ctx, MaxWorker, segments)
        Plat-->>Mgr: []*StandardDanmaku
        Mgr-->>Svc: MergeDanmaku + buildCommentResult + OpenCC
        Svc-->>Cache: 捕获 (status, body) 并写入 Ristretto
        Cache-->>Client: leader 与所有并发等待方各自写回完整响应
    end
```

### 3.2 关键并发安全设计

1. **认证票据无锁热更新**：`bilibili` 的 WBI Key（每日刷新）和 `youku` 的 `_m_h5_tk`/`cna`（每小时刷新）均通过 `atomic.Pointer` 存储不可变结构体快照，定时任务原子替换，请求协程无锁读取。
2. **OpenCC 异步加载**：字典在受管后台协程中加载完成后通过 `atomic.Pointer[opencc.OpenCC]` 发布，服务立即可响应请求且无竞态。
3. **Singleflight 并发背压与隔离**：
   - 使用 `DoChan` + `context.WithoutCancel` 配合配置的 `dandan.timeout`，防止单个等待方断连中止其余等待者的上游抓取。
   - 并发等待计数使用 `sync.Mutex + map[string]int32`，请求退出归零时立即 `delete`，杜绝内存泄漏。
4. **原子持久化**：`data.gob.gz`、`.xml` 与 `.ass` 均采用“同目录临时文件 + `bufio.Writer` 缓冲写入 + 显式 Flush/Close 检查 + `os.Rename`”模式，防止进程异常中断导致文件损坏。

---

## 4. 扩展新视频平台指南

1. 在 `internal/danmaku/manager.go` 中添加新平台常量（如 `Mango Platform = "mango"`）。
2. 在 `internal/platform/<newplatform>/` 下实现 `danmaku.Scraper` 接口（可选实现 `danmaku.MediaTypeParser`、`danmaku.MediaIDParser`、`danmaku.Job`）。
3. 在该包的 `init()` 中调用 `danmaku.RegisterPlatformFactory(...)` 注册工厂函数；分片抓取复用 `danmaku.FetchSegments`。
4. 在 `internal/platform/init.go` 中新增一行 `_ "danmaku-tool/internal/platform/<newplatform>"` 即可完成接入，无需修改 `cmd/` 或 `internal/app/`。
