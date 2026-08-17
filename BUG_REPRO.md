# Bug Reproduction

## 包的性质

当前 test_model_fix 保存的是被测模型修复后的结果源码，不是初始含 Bug 源码。要复现原始缺陷，必须检出下面固定的 parent SHA；不要在当前修复结果源码上期待重新出现修复前失败。生成系统使用的可信验证补丁和完整验证日志仅在本地留存，不提交到结果分支。

## 问题现象

车辆预约了 12:00 到 14:00 的进港窗口，在 13:00 到达时却被判定为窗口已关闭，预约状态仍为 scheduled。请调查并给出准确根因和实际证据，先不要修改代码。

## 含 Bug 版本

- 仓库：vance1028/silvergrove-04
- 仓库地址：https://github.com/vance1028/silvergrove-04.git
- parent SHA：4641bd62288203d96e170b39dd2768a331bc0fcf

## 复现步骤

```bash
git clone -- https://github.com/vance1028/silvergrove-04.git bug-repro
cd bug-repro
git checkout --detach 4641bd62288203d96e170b39dd2768a331bc0fcf
go test ./internal/domain -run TestGateAppointment_WithinWindow -count=1 -v
```

## 双架构完整错误信息

### linux/amd64

- 容器内复现预期退出码：1
- 容器内复现实际退出码：1

stdout：

```text
$ go test ./internal/domain -run TestGateAppointment_WithinWindow -count=1 -v
=== RUN   TestGateAppointment_WithinWindow
    reefer_test.go:48: arrival within window should succeed: gate appointment window has closed: arrived at 2026-08-17T13:00:00Z outside window 2026-08-17T12:00:00Z-2026-08-17T14:00:00Z
--- FAIL: TestGateAppointment_WithinWindow (0.00s)
FAIL
FAIL	freightcoord/internal/domain	0.003s
FAIL

```

stderr：

```text
warning: internal/domain/reefer_test.go has type 100755, expected 100644
warning: internal/domain/reefer_test.go has type 100755, expected 100644

```

### linux/arm64

- 容器内复现预期退出码：1
- 容器内复现实际退出码：1

stdout：

```text
$ go test ./internal/domain -run TestGateAppointment_WithinWindow -count=1 -v
=== RUN   TestGateAppointment_WithinWindow
    reefer_test.go:48: arrival within window should succeed: gate appointment window has closed: arrived at 2026-08-17T13:00:00Z outside window 2026-08-17T12:00:00Z-2026-08-17T14:00:00Z
--- FAIL: TestGateAppointment_WithinWindow (0.00s)
FAIL
FAIL	freightcoord/internal/domain	0.087s
FAIL

```

stderr：

```text
warning: internal/domain/reefer_test.go has type 100755, expected 100644
warning: internal/domain/reefer_test.go has type 100755, expected 100644

```

## 通过条件

准确定位窗口内到达被拒绝的 Go 文件、具体符号和完整时间判断因果机制，并用定向复现证据支持；调查结束时目标仓库保持零改动。
