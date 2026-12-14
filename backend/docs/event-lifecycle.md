# 事件交接与重投

> **读取时机**：改变订阅、事件身份、对象池、账本投影或取消行为之前
>
> **适用路径**：`backend/internal/infra/bus/eventbus/**`、`backend/internal/infra/pool/**`、`backend/internal/app/dispatcher/**`、`backend/internal/domain/schema/**`、`backend/internal/infra/adapters/shared/publisher.go`、`backend/internal/app/lambda/core/base.go`

## 路由与所有权

连接负责把原始 ID 转换为标准事件并保留来源、时间和顺序证据；[共享发布器](../internal/infra/adapters/shared/publisher.go)交给分发器。路由调整按连接独立处理，订阅生效前不能让脚本发出依赖它的指令。资源名称比较不能改变外部 ID 的原样表示。

调用 Publish 或 PublishTrades 后，调用方不再拥有池中对象，即使方法返回错误也不能读取或二次归还。扇出接收者拥有彼此独立的可变载荷；无订阅、取消、慢消费者、关闭或中途分配失败时，未交付的对象必须归还。[池](../internal/infra/pool)不能因等待一组资源而长期扣住不足的半组资源。订阅方要及时释放，并在停止前完成清理，不能跨回调保留可复用对象。

[订阅](../internal/infra/bus/eventbus/subscription.go)的 `Next` 交出一个事件租约，接收者仍须归还。每个订阅使用独立的有界先进先出队列，只有队满才替换本队列最旧的一件。入队、取出和替换共用同一把锁。就绪通知不是额外的事件缓冲。取消与退订时总线释放剩余租约。

公开 Trade 必须先借齐本次扇出要用的对象，入各自的订阅队列后不再占用普通池槽位。只有借用量和实际积压超过现有对象数时才按需分配，处理、驱逐和退订都要释放。慢消费者仍可能丢旧数据并使用更多内存。该约定不适用于放宽订单、余额、盘口或任意扩展载荷的容量。

## 持久化和回报

[持久总线](../internal/infra/bus/eventbus/durable.go)先写 outbox，再执行[账本投影](../internal/app/ledger/ledger.go)，然后交给[内存总线](../internal/infra/bus/eventbus/memory.go)。无策略订阅也要处理账户活动。内存分发是尽力交付，拥塞时可以驱逐旧事件；这条路径不保证无损或恰好一次。行情研究应使用有覆盖证明的独立归档。

分发器不等待凑批。同一连接已排队的连续公开 Trade 在一次提交中最多处理 32 条；其他事件、重复的身份与账户回报会中断这一批。先在[单条 SQL](../internal/infra/persistence/postgres/sql/events_outbox.sql)中确认本批全部写入，按本批的唯一标识匹配结果，不依赖返回顺序。随后按原顺序逐件投影、扇出，只合并成功件的交付标记。调用方必须按每件结果判断是否已交接，不得把入库视为策略已消费。取消后未投影的成交不会更新实时参考价。已提交的剩余事件仍可作为历史重投。

- 本地编码或数据库数据异常已确认整批拒绝时，逐项隔离输入。若获取连接失败或驱动证实未发送语句，首件按失败处理，其余逐件尝试。未能核实提交的批次不能按这两种方式补写，可能缺少整批实时通知。
- 回报和余额变动保持逐件持久交接，不能合入公开行情批次。关闭时已从源队列取出的下一件也必须参与账户排空。

同一客户订单跨 REST 与 WS 以交易所身份、原归属、不可变条款、累计量和累计价值核对。累计增加才新增敞口，已知的中间累计边界不能被后来一份同均价的回执覆盖。迟到的逐笔明细只有能证明分段时才细化汇总，费用只能归到匹配的成交。已退役实例不接收新策略回调。

账户投影以[订单存储事务](../internal/infra/persistence/postgres/order_store.go)为界。旧进程失去独占会话后仍可能拿到普通连接；写事务先进入共享启动屏障，再通过持有写锁的会话核对写入权。在途事务未结束时，新网关拒绝跨过启动检查。接管后旧网关不能在原事务之外补记成交。订单回报的重投只在账本已有场所身份或另有已核实回执时才能投影；没有绑定时保留候选，待原客户单号查证。

## 故障分界

| 位置 | 判定 | 恢复 |
| --- | --- | --- |
| 未确认持久交接 | 不能证明 outbox 已接受 | 账户事件有界重试；仍失败时锁住新单，先核对账本。诊断通道满也不能丢失停单信号 |
| 已保存，投影或扇出失败 | 部分接收方可能已收到 | 在同一分发器的五分钟内存去重窗口中，不再将同 ID 作为实时事件重发；重建或重启不保留这个窗口，交给持久重投。重投可修复账本，不能更新实盘参考价或触发新策略动作 |
| 已交付，交付标记失败 | 不能把计数解释成丢包 | 等待重投，验证同一订单未重复入账；不要手工创建一份新事件 |
| 身份或金额矛盾 | 已证实冲突保留在隔离记录；缺少验证本身不等于矛盾 | 查原客户单号与账户。未核实的候选回报可待确认再投，不能靠重放自己核实自己 |
| 正在关闭 | 市场订阅可以停止，已接收的账户回报仍需交接 | 核对 drain、检查点与写入权。异常退出后按[订单准入与对账](../../docs/order-safety.md)操作 |

变更事件字段时同步验证[编码、重投和取消](../internal/infra/bus/eventbus/durable_test.go)、[订阅清理](../internal/infra/bus/eventbus/memory_test.go)以及[分发重试](../internal/app/dispatcher/runtime_test.go)。调整批量交接和容量时另查[提交确认](../internal/infra/persistence/postgres/outbox_batch_test.go)、[取消和逐件结果](../internal/infra/bus/eventbus/trade_group_test.go)、[账户交错](../internal/app/dispatcher/runtime_batch_test.go)、[满队列语义](../internal/infra/bus/eventbus/subscription_test.go)与[可复现负载](gateway-e2e.md#实时链路与停单)。
