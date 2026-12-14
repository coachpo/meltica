# 浏览器验收

- 用 `TC_###_description.test.ts` 与含同一编号和操作行为的标题。使用 [test-helpers.ts](test-helpers.ts) 的 `test` 和 `BASE_URL`，保持网关重定向、独立数据库和外部网络隔离。用可见名称、角色及结果断言，不依赖组件实现细节。
