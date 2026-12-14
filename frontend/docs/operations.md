# 操作台部署与回退

在 `frontend/` 按[构建与运行](../README.md#构建与运行)生成 standalone 产物。目标必须是浏览器可达的网关地址，而非仅在构建网络内可解析的服务名。Next.js 在[构建时内联公开变量](https://nextjs.org/docs/app/guides/environment-variables#bundling-environment-variables-for-the-browser)；镜像按[构建边界](../.dockerignore)排除本地环境文件。修改容器启动环境不能重定向已有产物，也不能用 `NEXT_PUBLIC_API_AUTH_TOKEN` 私下提供令牌。

从目标浏览器检查实际请求地址、响应、HTTPS 和 CORS。若地址错误，用正确的 `NEXT_PUBLIC_API_URL` 重新构建，或回退到与当前网关契约相容的上一版镜像。跨单元升级须遵循[系统恢复顺序](../../docs/operations.md#升级与恢复)。
