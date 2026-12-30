# 维护说明

本仓库基于 [yuluo688/credit-manager](https://github.com/yuluo688/credit-manager) v1.10.1（MIT），由 Bdysj 独立维护，版本号从 2.0.0 开始。

与原版的区别：

- 消费额度和模型 Token 上限只按已结算用量判断，不再按最坏估算提前拒绝。
- 使用统计中的输入 Token 包含缓存读取和写入。
- OpenAI 和 Claude 格式的模型列表会附带每个模型支持的推理等级，数据来自 models.dev。
- Key 拉取模型列表时只返回该 Key 的可用模型，包括 Claude 格式的列表和用 `?key=` 并发拉取的情况。
- 预热失败提示会在同步成功、重新预热成功或该账号之后有成功请求时消失；遇到已下架的模型会换一个模型再试，最多 3 个。
- 所选时间内没有请求时，概览和使用统计会显示最近一条请求的时间。
- 统计实时语音用量并计入 Key 额度，需要宿主补丁，见 [host-patches](host-patches/README.md)。

## 发布新版本

1. 修改代码，并更新 `internal/service/service.go` 里的 `PluginVersion`，例如 `2.0.1`。
2. 提交并推送到 `main`，等待 Test 通过。
3. 推送同名标签，GitHub Actions 会测试、编译并发布 Release：

   ```bash
   git tag v2.0.1 && git push origin v2.0.1
   ```

4. 在 CLIProxyAPI 后台的插件商店刷新，对 credit-manager 点击更新。

版本号只用 `数字.数字.数字`，否则宿主无法判断新旧。Release 只提供 `linux_amd64`，其他平台可用 `scripts/build.sh` 自行编译。

## 服务器配置

```yaml
plugins:
  store-sources:
    - https://raw.githubusercontent.com/Bdysj/credit-manager/main/registry.json
```

从此来源安装后，宿主会记录来源，并拒绝官方商店对该插件的更新。不要在后台卸载后改从 Official 来源安装。

## 合并原版改进

```bash
git remote add upstream https://github.com/yuluo688/credit-manager.git
git fetch --no-tags upstream
git merge upstream/main
```
