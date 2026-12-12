# kos-updater 测试与覆盖率

本页承载从根 README 移出的构建、测试命令与覆盖率口径。

## 构建与测试

```sh
make lint        # gofmt 检查 + go vet
make test        # 生产包单测
make contract    # 安装契约（不计入单测覆盖率）
make cover       # 单测语句覆盖率门禁（默认 ≥80%）
make pack        # 写出 dist/kos-updater.tar 与 dist/kos-updater.tar.digest
```

`make cover` 报告 Go 语句覆盖率（不是行率）：分母为 `pkg/` 与 `cmd/` 生产代码的全部可执行语句，零命中计入；测试、契约与第三方代码不计入。`make contract` 是进程内包契约，不代替正式发行安装。

`make pack` 读 `assets/`（缺失即无 UI 资产），校验声明并产出带 `sha256:<hex>` 摘要的包；同一清单与资产总是产出同一结构与同一摘要。
