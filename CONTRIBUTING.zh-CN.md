# 参与互联桥开发

[English](CONTRIBUTING.md)

## 开始之前

参阅[开发指南](docs/zh-CN/development.md)准备环境和检查。修改连接或消息前，先看[架构](docs/zh-CN/architecture.md)与[协议](docs/zh-CN/protocol.md)。桌面 UI 改动须遵守[交互测试规范](docs/maintainers/ui-guidelines.md)。

## 准备改动

- 每次改动聚焦一个问题并补充回归测试。使用临时目录和虚构设备。协议变更要验证两个客户端。
- 仅在代码难以表达关键约束时加注释，使用简短英文。保留工具指令和第三方署名。
- 同步更新英文和简体中文。对照指南保持文件名、标题层级和可运行示例一致，提供双向语言链接。除了结构，还需人工核对语义。
- 执行 `python3 scripts/check-source.py` 和 `python3 scripts/check-docs.py`，再做相关[本地检查](docs/zh-CN/development.md#本地检查)。不要提交凭据、真实身份、日志和产物。

## 提交

说明用户可见变化及复现方法。列出测试平台、命令和未覆盖项。涉及发现、功耗或安装时，附上已有真机结果和升级路径。[安全问题](SECURITY.zh-CN.md)请私下报告。
