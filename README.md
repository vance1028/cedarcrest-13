# goldpricer

连锁金店总部每日闭店后统一重估黄金饰品挂牌价并核对库存的自动化
CLI 工具。它读取当日国际基准金价、各门店销售与以旧换新明细、在库
饰品台账三份输入，按配置的计价规则先做**预演**，输出每件饰品的建
议挂牌价、毛利变化与异常清单；预演通过后批量生成各门店次日**调价
单**与**盘点任务**。

设计目标：可配置、预演模式、幂等执行、失败重试、部分失败汇总、带
操作人与时间戳的审计记录，以及按日回放与对账。全部操作仅基于本地
文件，不启动任何 HTTP 服务，不依赖外部账号或云资源。

## 项目结构

```
cmd/goldpricer/main.go        CLI 入口（preview/apply/retry/replay）
internal/model/model.go       领域类型（输入、计价、异常、派发、状态）
internal/config/config.go     配置加载、默认值、校验、路径解析
internal/input/input.go        三份输入读取、交叉校验、内容指纹(SHA)
internal/pricing/pricing.go    计价引擎（基础金价+克重工费+品牌溢价+税率）
internal/anomaly/anomaly.go    异常检测（金价波动/克重账面不符/以旧换新未入账）
internal/dispatch/dispatch.go  按门店并发生成调价单与盘点任务，支持取消与重试
internal/audit/audit.go        追加式审计日志(JSONL) + 运行状态持久化 + 回放
internal/runner/runner.go      编排：预演→派发，幂等、部分失败重试、回放
config.json                    项目配置示例
data/*.json                    示例输入（2026-08-17）
```

9 个生产 Go 文件、8 个生产包、7 个测试文件、39 个测试函数。

## 数据流

```
三份输入(JSON)
   │  input.Read  → 校验 + 内容指纹 SHA
   ▼
pricing.Engine.PriceAll   →  每件饰品建议挂牌价 + 毛利变化
anomaly.Detector.Detect    →  异常清单（critical 阻断派发）
   │  runner.buildPreview → 写预演报告 + 运行状态(preview)
   ▼  通过 / -force
dispatch.DispatchAll(并发) →  各门店 <date>_price_sheet.json
                              + <date>_inventory_task.json
   │  任一门店失败仅标记该门店，不影响其他门店
   ▼
audit.Append              →  审计日志(操作人+时间戳)
audit.SaveState            →  运行状态(幂等、重试、回放)
```

## 输入

三份 JSON 文件，命名约定放在 `data_dir` 下：

- `<date>_gold_price.json`：当日基准金价（`price_per_gram`、`prev_close` 等）。
- `<date>_sales.json`：销售与以旧换新明细数组（`type` 为 `sale`/`trade_in`，
  trade-in 含 `trade_in_credit` 与 `credit_booked`）。
- `<date>_inventory.json`：在库饰品台账数组（`sku`、`store_id`、`weight`、
  `current_list_price` 等）。

## 计价规则（config.json 的 `pricing`）

```
costBasis   = baseGoldPrice * weight + laborPerGram * weight
pretaxPrice = costBasis * (1 + brandPremiumRate)
suggested   = pretaxPrice * (1 + taxRate)
grossProfit = listPrice / (1 + taxRate) - costBasis
grossProfitDelta = grossProfitNew - grossProfitOld
```

## 异常清单

| 类型 | 严重度 | 触发条件 |
| --- | --- | --- |
| `price_fluctuation` | critical（阻断派发） | `|price-prev_close|/prev_close > price_fluctuation_threshold` |
| `weight_book_mismatch` | warning | 销售记录克重与台账克重差值 `> weight_tolerance` |
| `tradein_credit_unrecorded` | warning | 以旧换新 `trade_in_credit>0` 且 `credit_booked=false` |

## 主要命令

```bash
# 预演：仅输出建议挂牌价、毛利变化与异常清单，不派发
goldpricer -config config.json -mode preview -date 2026-08-17

# 应用：预演通过后批量派发调价单与盘点任务（幂等）
goldpricer -config config.json -mode apply -date 2026-08-17

# 强制派发（即使存在 critical 异常）
goldpricer -config config.json -mode apply -date 2026-08-17 -force

# 重试单个失败门店（不影响其他门店）
goldpricer -config config.json -mode retry -run-id 2026-08-17-hq-finance -store store-002

# 按日回放与对账
goldpricer -config config.json -mode replay -date 2026-08-17
```

通用参数：`-operator` 覆盖操作人；`-data-dir` 覆盖输入目录；
`-run-id` 指定运行标识（默认 `<date>-<operator>`）。

## 幂等与失败恢复

- **幂等**：同一 `run-id` 下若运行状态为 `completed` 且输入内容指纹未变，
  再次 `apply` 直接跳过（`idempotent_skip=true`）。
- **部分失败重试**：某门店派发失败仅该门店标记为 `failed`，其他门店照常
  完成；可对失败门店单独 `retry`，或在输入未变时再次 `apply`（仅重试失败门店）。
- **输入变更**：内容指纹变化后再次 `apply` 视为新一次预演+派发。
- **审计与回放**：每次动作写入追加式审计日志；`replay` 按日期汇总审计条目
  与各运行状态，用于对账。

## 输出

- `state/<run-id>_preview.json`：预演报告。
- `state/<run-id>.json`：运行状态（阶段、各门店状态、重试次数等）。
- `state/audit.jsonl`：追加式审计日志。
- `output/<store-id>/<date>_price_sheet.json`：门店次日调价单。
- `output/<store-id>/<date>_inventory_task.json`：门店盘点任务。

## 测试方法

```bash
go fmt ./...
go mod tidy
go mod verify
go list -mod=readonly -m all
go build ./...
go test -timeout=120s -count=1 ./...
```

测试覆盖正常路径、错误路径、状态迁移（preview→dispatched→completed/failed）、
并发派发与 context 取消、以及部分失败重试与输入变更后的重新执行；全部不依赖
外部服务。

## Docker

```bash
# 构建（支持 amd64 与 arm64）
docker buildx build --platform linux/amd64,linux/arm64 -t goldpricer .

# 或单架构构建
docker build -t goldpricer .

# 运行：将配置、数据与输出目录挂入容器
docker run --rm \
  -v "$PWD/config.json:/config.json:ro" \
  -v "$PWD/data:/data:ro" \
  -v "$PWD/output:/output" \
  -v "$PWD/state:/state" \
  goldpricer -config /config.json -mode apply -date 2026-08-17

# 预演
docker run --rm \
  -v "$PWD/config.json:/config.json:ro" \
  -v "$PWD/data:/data:ro" \
  goldpricer -config /config.json -mode preview -date 2026-08-17
```

容器入口为 `/usr/local/bin/goldpricer`，最终镜像为 `scratch`，仅含编译后的
二进制；按需挂载数据与输出目录。该工具不提供 HTTP 服务，故不暴露端口。

## 运行依赖

- Go 1.26（`go.mod` 中 `go 1.26`，无 toolchain）。
- 仅使用标准库，无第三方依赖。
