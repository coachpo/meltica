export const transfers = {
  'Review transfers again': '请重新核对划转',
  'Cannot read the transfer journal': '无法读取划转台账',
  'Cannot verify transfer availability': '无法核实网关是否支持划转',
  'The unresolved requests changed. Close this confirmation and review the affected connections again.':
    '未决划转已变化。请关闭确认窗口，重新审阅受影响的连接。',
  'No changes were made. Check the gateway and read the journal again before continuing.':
    '未执行此次变更。请检查网关，重新读取台账后再继续。',
  'Retry journal check': '重新读取台账',
  'Conflicting transfer details': '划转信息冲突',
  'The response does not match the original request. Keep the ID and check the original terms. Do not send again.':
    '回执与原请求不符。请保留请求 ID，核对原划转条款，切勿重复发送。',
  'Original terms': '原划转条款',
  'An older journal response was received. Keeping the last verified result.':
    '台账返回了旧记录。此处保留最近一次已核实的结果。',
  'Other unresolved requests in this tab': '本标签页中其他待核对的请求',
  'Review request {id}': '核对请求 {id}',
  'Funding wallet': '资金账户',
  'Trading account': '交易账户',
  'Spot wallet': '现货账户',
  'Cross margin': '全仓杠杆',
  'USDⓈ-M futures': 'U 本位合约',
  'COIN-M futures': '币本位合约',
  'Options wallet': '期权账户',
  'Portfolio margin': '组合保证金',
  'Separate accounts': '分立账户',
  'Spot mode': '现货模式',
  'Futures mode': '合约模式',
  'Multi-currency margin': '跨币种保证金',
  'Portfolio margin Pro': '专业组合保证金',
  'Sub-account': '子账户',
  'Choose a supported source wallet.': '请选择受支持的转出账户。',
  'Choose a direct destination.': '请选择可直接划入的账户。',
  'Enter a valid exchange asset code.': '请输入有效的交易所币种代码。',
  'Enter a positive plain decimal, up to 36 fractional digits.':
    '请用普通十进制输入正数，最多 36 位小数。',
  Granted: '已授权',
  Denied: '未授权',
  Conditional: '有条件',
  Succeeded: '成功',
  Unconfirmed: '结果未确认',
  'Inspected account': '已检查的账户',
  'Account reference': '脱敏账户标识',
  'Account mode': '账户模式',
  'Spot trading access': '现货交易权限',
  'Internal transfer access': '内部划转权限',
  'Public quotes say nothing about these permissions. Conditional access still depends on the exchange and the selected asset.':
    '公开行情不能证明账户权限。有条件的权限还取决于交易所限制和所选币种。',
  'Spot and derivatives share the trading account. There is no separate transfer between them.':
    '现货与衍生品共用交易账户，两者之间无需另行划转。',
  'Use the portfolio margin wallet for eligible positions. Separate derivatives wallets are unavailable.':
    '符合条件的仓位使用组合保证金账户，无法单独选择衍生品账户。',
  'Separate balances may require a transfer before trading. Only verified direct routes are selectable.':
    '分立账户可能需要交易前划转。只能选择已核实的直达路径。',
  'Only routes reported for this account are available. No intermediate transfers are made.':
    '仅支持该账户返回的路径，不执行中间划转。',
  'Supported and unavailable routes': '支持及不可用的路径',
  'Wallet routes': '账户划转路径',
  'Source wallet': '转出账户',
  'Direct destinations': '可直接划入',
  'Unavailable destinations': '不可划入',
  'Unlisted routes, sub-accounts, withdrawals and transfers between exchanges are not supported.':
    '不支持未列出的路径、子账户、提现或跨交易所划转。',
  'Affected strategy instances': '受影响的策略实例',
  'Includes local providers using this API key. Other keys and external clients are not visible.':
    '包含使用同一 API 密钥的本地连接。其他密钥和外部客户端不可见。',
  'Known dependencies': '已知依赖',
  'No known local dependencies.': '无已知本地依赖。',
  'Trading mode': '交易模式',
  'Copy request ID': '复制请求 ID',
  'Request ID': '请求 ID',
  'Available at review': '复核时可划出',
  'Balance field': '余额字段',
  'Balance checked': '余额核实时刻',
  'Review internal transfer': '复核内部划转',
  'Confirm transfer': '确认划转',
  'Moves actual account funds': '将移动实际账户资金',
  'This is not a simulation. The transfer can reduce available trading collateral. Strategies and existing orders will not be stopped.':
    '这不是模拟操作。划转可能减少可用交易保证金，不会停止策略或撤销已有订单。',
  'Review expires': '复核有效期至',
  'No funds are reserved yet. The gateway rechecks the account, balance and local dependencies before sending.':
    '尚未预留资金。发送前，网关将再次核对账户、余额及本地依赖。',
  'Waiting for the gateway. Do not send another transfer.': '等待网关回执。请勿再次发起划转。',
  'Review expired or account changed. Close this review and inspect the account again.':
    '复核已过期或账户已变化。请关闭本次复核并重新检查账户。',
  'I verified the account, direction, asset and amount and understand this moves funds.':
    '我已核对账户、方向、币种和金额，并了解此操作会移动资金。',
  'Direct transfer': '直接划转',
  'Choose source': '选择转出账户',
  'Destination wallet': '转入账户',
  'Choose destination': '选择转入账户',
  'Reverse direction': '交换转入和转出账户',
  'Asset code': '币种代码',
  'Use the exchange asset code, not a trading pair.': '使用交易所币种代码，不要输入交易对。',
  'Native units. No thousands separators or exponents.':
    '使用币种原生单位，不加千位分隔符，不使用科学计数法。',
  'Checking balance…': '正在核对余额…',
  'Check balance and review': '核对余额并复核',
  'This signed read checks the transferable amount. It does not move funds.':
    '此操作发送签名查询以核对可划出金额，不会移动资金。',
  'The account or its local dependencies changed. Inspect it again.':
    '账户或本地依赖已变化。请重新检查。',
  'Inspecting account…': '正在检查账户…',
  'Inspect again': '重新检查',
  'Inspect account': '检查账户',
  'Provider settings': '连接设置',
  'This provider has no private credentials. Market data access alone cannot authorize a transfer.':
    '此连接未配置私有凭据。仅有行情访问权无法授权划转。',
  'Inspection sends a signed account read. It does not start the provider or move funds.':
    '检查会发送签名账户查询，不会启动连接或移动资金。',
  'The connection changed. Inspect the account again.': '连接已变化，请重新检查账户。',
  'No transfer route is authorized for this account and key.': '此账户及密钥没有可用的划转路径。',
  'Inspect a connection': '检查连接',
  'Choose a provider': '选择连接',
  'Add a provider': '添加连接',
  'This adapter does not support internal transfers.': '该适配器不支持内部划转。',
  'Provider not found. Its previous records remain in the journal.':
    '未找到连接。原有记录仍保留在划转台账中。',
  'Check at exchange': '向交易所核对',
  'Do not send again. An acknowledgment is not settlement. New debits from the same wallet and asset are blocked while the outcome is unresolved.':
    '请勿重复提交。回执不代表到账。结果未核实前，将阻止从同一来源钱包划出同种资产。',
  'Checking performs a signed lookup only. It never resends the transfer.':
    '核对只发起签名查询，不会再次发送划转。',
  'Exchange checks are disabled on this gateway.': '网关未启用交易所核对。',
  'Exchange history confirms this transfer. Balance snapshots may update later.':
    '交易所记录确认此划转成功。余额快照可能稍后更新。',
  'Local authorization changed before dispatch. Not sent.': '发送前本地授权状态已变化。未发送。',
  'The transfer failed. Check the original account before making a new request.':
    '划转失败。再次发起前请核对原账户。',
  Requested: '请求时间',
  'Last journal update': '台账更新时间',
  'Exchange transfer ID': '交易所划转 ID',
  'Copy exchange ID': '复制交易所 ID',
  'Result code': '结果代码',
  'Transfer result': '划转结果',
  'No verified result': '结果未核实',
  'Keep this request ID. A missing record after an interrupted request does not prove that no transfer was sent.':
    '请保存请求 ID。请求中断后查不到记录，不能证明划转未发送。',
  'Receipt not saved': '回执未保存',
  'Keep the original receipt and verify it at the exchange. Do not resubmit.':
    '请保留原始回执，向交易所核实。请勿重复提交。',
  'Local journal': '本地台账',
  'Read local record': '读取本地记录',
  'Local record': '本地记录',
  'Transfer journal': '划转台账',
  'Reload local journal': '刷新本地台账',
  'Enter the complete request ID.': '请输入完整的请求 ID。',
  'Find by request ID': '按请求 ID 查找',
  'Journal connection: {name}': '台账连接筛选：{name}',
  'Filter to {name}': '仅显示 {name}',
  'Provider, account, asset or ID': '连接、账户、币种或 ID',
  'No longer in this filter': '不再符合当前筛选',
  'Newer results have changed this page. Reload the journal to check the latest matches.':
    '新回执已改变本页内容。请刷新台账，核对最新的筛选结果。',
  'No matching transfers.': '没有匹配的划转。',
  'No recent transfer records.': '近期没有划转记录。',
  'Last request in this tab': '本标签页最近一次请求',
  'View result': '查看结果',
  'Check the original request before taking another action.': '执行其他操作前请先核对原请求。',
  'Before moving funds': '划转前须知',
  'This moves actual funds within one exchange account, even if your strategies use dry run mode.':
    '此操作会在同一交易所账户内部移动实际资金，即使策略处于只演练模式也不例外。',
  'Choose a direct route and check the available amount. A transfer requires separate confirmation and never starts automatically.':
    '请选择直达路径并核对可划出金额。划转需要单独确认，不会自动发起。',
  'Unconfirmed orders or debits can block new transfers from the same source wallet and asset.':
    '尚未核实的订单或划出可能阻止同一转出账户、同一币种的新划转。',
  'Move funds between supported wallets on the same exchange account or verify an earlier request.':
    '在同一交易所账户内的受支持账户之间划转资金，或核对先前请求。',
  'Transfer availability': '划转可用性',
  'Manual transfers unavailable': '手动划转不可用',
  'Transfers and signed account checks are disabled. The local journal is still available with a gateway token.':
    '划转和签名账户查询已禁用。仍可凭网关令牌读取本地台账。',
  'This gateway does not provide authenticated access to transfers or their history.':
    '此网关未开放划转或历史记录的认证访问。',
  'Enter your gateway token to view private transfer history. Do not enter exchange credentials here.':
    '请输入网关令牌查看私有划转历史。请勿在此输入交易所凭据。',
  'Account inspected': '已检查账户',
  'Could not inspect account': '无法检查账户',
  'Transfer not ready': '划转条件未满足',
  'Check the transfer journal before taking another action': '执行其他操作前请核对划转台账',
  'Transfer not confirmed': '划转尚未确认',
  'account service unavailable': '账户服务不可用',
  'transfer permission unavailable': '无可核实的划转权限',
  'unsupported internal account path': '不支持此内部划转路径',
  'invalid transfer request': '无效的划转请求',
  'available amount could not be verified': '无法核实可划转金额',
  'insufficient available amount': '可划转金额不足',
  'review expired or account changed': '复核已过期或账户已变化',
  'transfer request ID already bound to different terms': '此请求 ID 已绑定其他划转条款',
  'transfer record not found': '未找到划转记录',
  'transfer result could not be confirmed': '无法确认划转结果',
  'transfer journal unavailable': '划转台账不可用',
  'manual transfers disabled': '手动划转已禁用',
  'transfer access disabled': '划转访问已禁用',
  dispatch_unconfirmed: '发送情况未核实',
  not_sent: '未发送',
  unsupported_path: '路径不受支持',
  unsupported_mode: '模式不受支持',
  receipt_mismatch: '回执与原请求不匹配',
  result_not_persisted: '结果未持久化',
  'Gateway token rejected': '网关令牌无效',
  'Private data was cleared. Set a new token in Access.':
    '已清除私有数据。请在访问设置中输入新令牌。',
  'All unresolved': '全部未核实',
  'Search the complete local history. Reading the journal does not contact the exchange.':
    '可搜索全部本地历史记录。读取台账不会联系交易所。',
  'Checking…': '正在核对…',
  'Check local dispatch': '核对本地发送状态',
  'The exchange returned an ID but the journal did not save it. The gateway cannot verify it from this record.':
    '交易所已返回 ID，但台账尚未保存。网关无法凭此记录核对。',
  'A local check can release this debit only after verifying that it was never sent.':
    '仅当本地核对证实请求未发送时，才能解除此次划出的占用。',
  'Do not resubmit. Verify the original request ID.': '请勿重复提交。请核对原请求 ID。',
  awaiting_dispatch: '等待本地发送授权',
  'unknown or incorrectly cased JSON property': 'JSON 属性名称未知或大小写有误',
  'invalid transfer state': '划转状态无效',
  'The local journal has no usable Binance transfer ID. Do not match by amount or time. Verify the original request in the exchange account.':
    '本地台账没有可用于核对的 Binance 划转 ID。请勿按金额或时间匹配，请到原交易所账户核实此请求。',
  'Private history disabled': '私有历史已禁用',
  'Private data was cleared. The gateway no longer allows access to account history.':
    '已清除私有数据。网关已不再允许读取账户历史。',
} as const;
