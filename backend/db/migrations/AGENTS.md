# 数据库迁移

- 用下一个编号成对添加 `.up.sql` 与 `.down.sql`；保持 `embed.go` 的嵌入入口，更新 [CLI 往返用例](../../cmd/migrate/main_test.go)的版本断言。不要只验证磁盘文件而遗漏二进制内嵌路径。
