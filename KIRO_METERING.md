# Kiro Opus 的独立积分结算（隔离候选）

本分支基于 Credit Manager v2.0.4。金额与缓存统计是两个独立维度：只有 Kiro 的原始 `meteringEvent` 可以决定积分；只有原始 `tokenUsage` 可以证明缓存读写。`claude` 路由的缓存读数不能代替 `kiro4cpa` 验收。不得从积分差、输入长度或上下文百分比推算缓存 token。

## 组件契约

1. `kiro4cpa` 在 `api_domain: kiro` 下按模型开启 `native_credits_model`。成功响应中的单个有效积分事件通过插件内部 `usage_measurements` 返回，流式附在最后一次 `host.stream.emit` 上，不进用户 SSE 或响应正文。`native_cache_model` 是独立的断点转换开关。
2. 隔离测试宿主是 CLIProxyAPI **v8.1.37**（`8dbe34fb`），不是现有 v8.1.11。使用其原生计量协议将 `credits` 规范化为 `kiro4cpa:credits`。额外补丁把 Credit Manager 在嵌套调用中写入的预扣单号经调用上下文带回 **JSON ABI** `usage.handle` 顶层 `credit_manager_reservation_id`。只扩展向 `credit-manager` 发送的 Kiro Opus 成功记录。不能依赖客户端、模型输出或上游响应头提供关联号。二进制 ABI 未扩展。
3. 单价由运营方明确指定，单位为每个 credit 扣多少微美元（1 USD = 1,000,000 微美元），不预置生产汇率。不要把每百万 token 的价目直接填作积分单价。预扣与最终扣费不同，核对时要同时核查用量账本、预扣单、余额和审计事件。

以下是关闭状态的配置片段；只合并对应字段，不覆盖其他配置。隔离测试时把 `native_credits_model` 改为 `claude-opus-5.5`，设置测试用正整数单价，再开启结算。

```yaml
plugins:
  configs:
    kiro4cpa:
      native_credits_model: ""
    credit-manager:
      pricing:
        kiro_credits:
          enabled: false
          micro_usd_per_credit: 0
```

## 对账规则

只有已开启、成功的 `kiro4cpa` + `claude-opus-5.5` 请求可按积分结算。费率在开始跟踪预扣单时记录。对可信的单个 `kiro4cpa:credits` 数值乘以费率，向上取整到微美元，只取整一次。显式零可结算为零；缺失、重复、单位错误或溢出的计量不能当成零价，保留原用量结算逻辑。成功按积分结算的 `usage_ledger.source` 为 `kiro_credits`，`kiro_credits_settled` 审计事件记录积分、单价、原金额与最终金额。积分不是额外加收项。

关联仅对进程内尚在跟踪的预扣单有效。未能精确关联、超时或重启后到达的回调不应按相近时间猜配；应检查仍按 token 计价的目标请求。回调迟到时原账可能先显示 token 金额，核对最终余额及审计事件，不要重复扣款。

## 复现与验收

在干净的 v8.1.37 完整 Git checkout 下运行，设置 `CM` 为本仓库绝对路径。Go 模块压缩包不含嵌套的动态加载器测试模块，不能代替完整源码。

```sh
git apply --check "$CM/host-patches/cliproxyapi-v8.1.11.patch"
git apply "$CM/host-patches/cliproxyapi-v8.1.11.patch"
git apply --check "$CM/host-patches/kiro-reservation-v8.1.37.patch"
git apply "$CM/host-patches/kiro-reservation-v8.1.37.patch"
go test -count=1 ./internal/pluginhost ./internal/client/codex/live ./internal/api/handlers/management ./internal/runtime/executor/helps ./sdk/cliproxy/usage ./sdk/api/handlers/claude
```

两个插件各自运行 `go test -race -mod=readonly -count=1 ./...` 和 `go vet -mod=readonly ./...`。宿主升级涉及共享服务，补丁能应用不等于与现网定制等价。发布前另行核对现网宿主全部定制差异、插件版本选择、配置兼容性和目标架构。隔离实例只使用假密钥及临时数据库；验证流式、非流式、零值、缺失、异常、并发、重复回调和延迟回调。对照 Claude、Codex、非目标 Kiro 的原始用量和结算金额，不能只验证进程启动。

上线还要求：在同一授权 Kiro 账号、同模型、同前缀的重复请求中，原生 `cacheReadInputTokens > 0` 且下游一致；真实积分与同笔账单能核对；费率已获确认。缺任一项则不部署，不因其他账号命中而放宽条件。

## 回退

变更前保存旧镜像摘要、完整配置、插件校验值和 SQLite 一致性备份（含在途预扣核对）。先停止新请求并排空在途回调，关闭积分计价，再关闭积分透传，验证原 token 结算。若仍异常，在维护窗口切回旧镜像、插件和原配置，核对健康、版本、账单及其他路由。不要用旧库直接覆盖含新交易的账本；错误结算按预扣单号逐笔审计、对账和更正。
