## 说明

<!-- 这次改动做了什么，为什么。 -->

## 类型

- [ ] 修复 bug
- [ ] 新功能
- [ ] 重构 / 整理
- [ ] 文档
- [ ] 构建 / CI
- [ ] 其他

## 变更范围

<!-- 列出自 .github/ 以外被修改的目录或文件，例如 internal/relay/、web/src/。 -->

## 验证方式

<!-- 勾选你实际跑过的项。没验证过的不要勾。 -->

- [ ] `go build ./...` 通过
- [ ] `go vet ./...` 通过
- [ ] `go test ./...` 通过
- [ ] `gofmt -l .` 无输出
- [ ] 前端 `npm run typecheck` 通过
- [ ] 前端 `npm run build` 通过
- [ ] 手动实测（说明测了什么）

## 检查清单

- [ ] 没有提交构建产物（`dist/`、`web/dist/`、`internal/assets/dist/` 除外）
- [ ] 没有提交密钥、token 或个人路径
- [ ] 新增的二进制/文本文件已按需在 `.gitattributes` 中声明
- [ ] 涉及界面改动的，已同步更新 README 的相关描述
