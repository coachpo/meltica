export const sources = {
  'Git sources': 'Git 来源',
  'Git strategy sources': 'Git 策略来源',
  'Strategy sources': '策略来源',
  'strategy sources': '策略来源',
  'Register your first strategy': '登记第一份策略',
  'Refresh the runtime after registration. No instance starts automatically.':
    '登记后还需刷新运行时，不会自动启动实例。',
  'From a repository': '从仓库选择',
  'Sync a source, inspect the scripts and select the revisions to register.':
    '同步来源，查看源码，选择要登记的修订。',
  'From local JavaScript': '使用本地 JavaScript',
  'Open a file, paste code or start from the module template.':
    '选择文件、粘贴代码或使用模块模板。',
  'Review and confirm a runtime refresh to make the registered revisions available.':
    '核对并确认刷新运行时后，即可使用已登记的修订。',
  'Add source': '添加来源',
  'Add a Git source': '添加 Git 来源',
  'Repository address': '仓库地址',
  'Use official repository': '填入官方仓库地址',
  'HTTPS, SSH or an absolute file:/// URL. Never include a password or token.':
    '支持 HTTPS、SSH 或绝对路径 file:/// 地址。请勿填写密码或令牌。',
  'Use a repository URL without credentials, query or fragment.':
    '请使用不含凭据、查询参数或片段的仓库地址。',
  'Branch, tag or full commit': '分支、标签或完整提交哈希',
  'Leave blank to follow the default branch.': '留空以跟随默认分支。',
  'Only Sync reads Git. Adding this address will not load any scripts.':
    '只有同步时才会读取 Git。添加地址不会加载脚本。',
  'Adding source…': '正在添加来源…',
  'Source added': '已添加来源',
  'Check the repository and ref, then sync to read its first snapshot.':
    '请核对仓库与引用，再同步以读取首份快照。',
  'No Git sources': '还没有 Git 来源',
  'Add the official repository or another source. You can inspect its scripts before registration.':
    '添加官方仓库或其他来源。登记前可查看脚本内容。',
  'Enter the gateway token to manage sources and inspect private scripts. Git credentials stay on the gateway.':
    '请先设置网关令牌，再管理来源或查看私有脚本。Git 凭据只在网关端配置。',
  Repository: '仓库',
  'Git ref': 'Git 引用',
  Commit: '提交哈希',
  Publisher: '发布者',
  'Last successful sync': '上次成功同步',
  'Not synced': '尚未同步',
  'Snapshot available': '快照可用',
  'Sync failed': '同步失败',
  Sync: '同步',
  'Syncing…': '正在同步…',
  'Sync {name}': '同步 {name}',
  'Snapshot updated': '快照已更新',
  'Browse snapshot': '查看快照',
  'Browse {name}': '查看 {name} 的快照',
  'Remove source': '移除来源',
  'Remove {name}': '移除 {name}',
  'Remove this Git source?': '移除此 Git 来源？',
  'Remove the subscription and its snapshot only. Registered scripts, name ownership, aliases and instances will not change.':
    '仅移除订阅和快照。已登记的脚本、名称归属、别名和实例均保持不变。',
  'Source removed': '已移除来源',
  'The last successful snapshot is still available. Check its commit before registering.':
    '仍可使用上次成功同步的快照。登记前请核对提交哈希。',
  'Source snapshot': '来源快照',
  'source snapshot': '来源快照',
  'Read snapshot': '读取快照',
  'Source script': '来源脚本',
  'source script': '来源脚本',
  'Check the commit and inspect scripts before registering them. Syncing alone does not load code.':
    '请先核对提交哈希并查看脚本，再登记版本。单独同步不会加载代码。',
  'Sync this source to read the first snapshot.': '同步此来源以读取首份快照。',
  'This snapshot contains no revisions.': '此快照没有策略版本。',
  'Reload sources': '重新读取来源列表',
  'Reload snapshot': '重新读取快照',
  'Source revisions': '来源版本',
  'Filter by strategy, alias or hash': '按策略、别名或哈希筛选',
  'Select available': '选择可登记项',
  'Select all matching revisions': '选择全部匹配的可登记版本',
  'Review registration': '核对登记',
  'Preparing review…': '正在准备核对内容…',
  'Register revisions': '登记版本',
  'Confirm registration': '确认登记',
  'Select {name} · {tag} · {hash}': '选择 {name} · {tag} · {hash}',
  'Source aliases': '来源别名',
  'Script contract': '脚本契约',
  'Contract {version}': '契约 {version}',
  'Supported contracts: {versions}': '支持的契约：{versions}',
  'Already pinned to contract {version}. Use a different revision.':
    '此哈希已固定到契约 {version}。请选择其他修订。',
  'registered script uses a different contract': '此哈希已登记，脚本契约与来源声明不同。',
  'Not compatible': '不兼容',
  'Name conflict': '名称冲突',
  'Claimed by {name}': '名称归属：{name}',
  Registered: '已登记',
  'New revision': '新版本',
  'First registration must include the source latest for: {names}.':
    '首次登记必须同时选择以下策略在来源中的 latest：{names}。',
  'Include required latest': '补选所需的 latest',
  'The source latest is incompatible. Select a different snapshot.':
    '来源中的 latest 不兼容，请更换快照。',
  'Move latest for {name}': '移动 {name} 的 latest',
  'Alias changes': '别名变动',
  'Unchanged aliases': '保留原指向的别名',
  'Existing aliases keep their current targets unless explicitly moved.':
    '已有别名保留当前指向，除非明确选择移动。',
  'No alias changes': '别名不变',
  'No instance would follow these changes.': '没有实例会跟随这些变动。',
  'Instance pins change only on a separate refresh. Running instances can restart then.':
    '只有另行刷新后，实例固定的版本才可能改变，届时运行中的实例可能重启。',
  'Reserve names for this publisher': '将名称绑定到此发布者',
  'These names stay reserved even if you remove the source or delete all its revisions. Local uploads remain available.':
    '即使移除来源或删除全部版本，这些名称仍归此发布者。仍可上传同名本地脚本。',
  'Selected revisions': '所选版本',
  'Already registered': '已登记',
  'No registry changes': '注册表无变化',
  'Registration runs module initialization. Only register scripts you trust. No instance will start or switch now.':
    '登记会运行模块初始化代码。请只登记可信脚本。此操作不会启动实例或切换版本。',
  'Revisions registered': '版本已登记',
  'Refresh the runtime separately to load them. Existing instances keep their current pins until then.':
    '请另行刷新运行时以加载这些版本。在此之前，已有实例保留当前固定版本。',
  'Return to library': '返回策略库',
  'Local upload': '本地上传',
  'Registration source': '登记来源',
  'Move latest if the strategy exists': '策略已存在时移动 latest',
  'Move the version tag if it is in use': '版本标签已被占用时移动它',
  'Existing aliases': '已有别名',
  'Verify the script and its origin before starting this instance.': '启动前请核对脚本及其来源。',
  'Gateway token required for Git scripts.': '查看 Git 脚本需要网关令牌。',
  'Source action not confirmed. Reload sources and check the registry before trying again.':
    '来源操作结果未确认。重试前请重新读取来源并核对注册表。',
  'The source changed. Reload the snapshot and review it again.':
    '来源已变化，请重新读取快照并再次核对。',
  'Script verification requires Web Crypto. Open the console on localhost or HTTPS.':
    '校验脚本需要 Web Crypto。请通过本机回环地址或 HTTPS 打开操作台。',
  'The script does not match the reviewed SHA-256.': '脚本与核对过的 SHA-256 不一致。',
  'The gateway did not confirm the registered revision. Check the registry before trying again.':
    '网关未确认已登记的版本。重试前请检查注册表。',
  'configure gateway authentication before managing strategy sources':
    '请先配置网关身份验证，再管理策略来源',
  'configure gateway authentication before viewing Git source':
    '请先配置网关身份验证，再查看 Git 源码',
  'strategy source not found': '找不到策略来源',
  'strategy repository and ref already configured': '该策略仓库和引用已配置',
  'strategy source changed; review its snapshot again': '策略来源已变化，请重新核对快照',
  'strategy source sync already in progress': '该来源正在同步',
  'strategy source sync timed out': '策略来源同步超时',
  'strategy source sync canceled': '策略来源同步已取消',
  'invalid strategy snapshot; run gateway validate on this commit':
    '策略快照无效，请在该提交中运行 gateway validate',
  'could not store the strategy snapshot': '无法保存策略快照',
  'could not synchronize the strategy source': '无法同步策略来源',
  'git executable unavailable on gateway': '网关找不到 Git 可执行文件',
  'could not read the temporary repository': '无法读取临时仓库',
  'could not find the requested Git ref or commit': '找不到指定的 Git 引用或提交',
  'access to the Git source was denied; check the gateway credentials':
    'Git 来源拒绝访问，请检查网关的 Git 凭据',
  'could not verify the repository host': '无法验证仓库主机',
  'could not read the Git repository; check its address, ref and gateway access':
    '无法读取 Git 仓库，请检查地址、引用和网关权限',
  'gateway Git configuration is unavailable': '网关的 Git 配置不可用',
  'cannot create temporary Git repository': '无法创建临时 Git 仓库',
  'unexpected Git commit': 'Git 提交与请求不符',
  'ambiguous Git ref; use refs/heads/ or refs/tags/':
    'Git 引用有歧义，请使用 refs/heads/ 或 refs/tags/',
  'requested Git ref not found': '找不到指定的 Git 引用',
  'unsupported Git object format': '不支持此 Git 对象格式',
  'incomplete Git object': 'Git 对象不完整',
  'oversized Git response': 'Git 响应过大',
  'use an HTTPS, SSH, user@host:path or absolute file:/// repository without credentials, query or fragment':
    '请使用不含凭据、查询参数或片段的 HTTPS、SSH、user@host:path 或绝对路径 file:/// 仓库地址',
  'invalid Git branch, tag or commit': 'Git 分支、标签或提交无效',
  'unsupported strategy contract': '脚本契约版本不兼容',
  'strategy registry changed; review registration again': '策略注册表已变化，请重新核对登记内容',
  'selected strategy module failed validation': '所选策略模块未通过校验',
  'strategy source operation unavailable': '策略来源操作暂不可用',
  'source update unconfirmed; verify the sources and registry before retrying':
    '来源变更结果未确认，重试前请核对来源及注册表',
  'module name does not match the selected strategy': '模块名称与所选策略不一致',
  'include the source latest in the selected revisions': '请同时选择来源中的 latest 版本',
  'selected revision is absent from the source snapshot': '来源快照中没有所选版本',
  'stored source bytes do not match the selected hash': '已保存的源码字节与所选哈希不符',
  'strategy {name} belongs to {publisher}': '策略 {name} 已归属 {publisher}',
  'include the source latest when first registering {name}':
    '首次登记 {name} 时需同时选择来源中的 latest',
  'Access changed. Review the action again.': '访问授权已变化，请重新核对此操作。',
  'This name belongs to a Git source. Local edits also require a token to read.':
    '此名称归属于 Git 来源。读取同名本地编辑稿也需要令牌。',
  'Refresh impact': '刷新影响',
  'Keeps the current pin': '保持当前固定版本',
  '{count} sources': '{count} 个来源',
  'No successful sync': '尚未成功同步',
  'registered script missing; restore verified registry data first':
    '已登记的脚本文件缺失，请先恢复已核实的注册表数据',
  'strategy source unavailable': '策略源码不可用',
  'Git sources disabled': 'Git 来源已停用',
  'Editing a local copy does not change the Git repository.': '编辑本地副本不会修改 Git 仓库。',
} as const;
