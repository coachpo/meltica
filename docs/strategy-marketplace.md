# Git 策略来源

> **读取时机**：制作策略来源、修改分发格式、同步、名称归属或登记流程之前
>
> **适用路径**：按主题

网关从 Git 读取一次提交的快照。操作员选中并登记修订，刷新后才能在当前进程选择它们。来源不同于交易连接；它不能访问账户、派单或划转。能读取某个仓库不等于其中的程序可以信任。

## 发布格式

根目录有两个 UTF-8 JSON 对象，大小写精确，拒绝重复键、未知字段、空值替代必填值和额外文档。映射键不能是 `__proto__`。索引 `marketplace.json` 只有一个字段：

```json
{"name":"Sample instruments"}
```

显示名为非空单行，至多 128 个 UTF-8 字节，无首尾空白。它不是身份。另一个文件 `registry.json` 的键是小写策略名。每个名称包含：

| 字段 | 约定 |
| --- | --- |
| `hashes` | 非空。每个键为 `sha256:` 加脚本原始字节的 64 位小写十六进制摘要，同一摘要不能分配给多个名称 |
| `hashes[hash].path` | 精确的 `<name>/<digest>/<name>.js`，中间目录不带 `sha256:`。文件和目录不沿符号链接，大小写须匹配；Git 子模块不能替代文件 |
| `hashes[hash].tag` | 该修订的版本标签。可以和源码内的构建标签不同；不据此推导别名 |
| `hashes[hash].contract` | 所需的[脚本契约](strategy-authoring.md)版本，整数 1 到 2147483647；兼容判定用精确版本，不修改源码 |
| `tags` | 区分大小写的别名到**同名**哈希的映射，必须含 `latest`。多个别名可指同一修订；修订也可仅以哈希引用 |

策略名不能占用注册表根目录保留的 `.git`、`registry.json` 和 `marketplace.json`。名称、别名和版本须能按[选择器](strategy-runtime.md#清单目录与固定版本)无歧义解析。禁止空值、首尾空白、单独的点、连续两点、反斜线、斜线、冒号、`@` 和 NUL；名称不能是裸摘要。名称为 `sha256` 时，不能加一个会形成裸内容摘要的标签。

索引、清单、每个脚本均为普通非空 UTF-8 文件，分别不超过 1 MiB，全部登记脚本合计不超过 64 MiB。脚本的 BOM 和每个换行字节都计入哈希。用 `.gitattributes` 固定字节，避免格式化已发布的文件。新程序使用新目录；把脚本、清单和别名一起提交。不必给网关提供历史记录或其他文件。不要在仓库中放入令牌或在清单中自报发布者。

维护官方来源时，不把工具或 Agent 指引放进修订目录。变更别名时逐项核对目标文件、摘要目录和清单键。通过 PR 审阅稳定版本的晋级，保留回滚所需的旧修订直至核对完所有固定版本；新增试验版本不代表应移动 `latest`。清理前先核对未登记脚本并取得授权，使用来源仓库自己的清理流程，不对网关目录运行来源工具。

## 本机制作与验证

以下例子在仓库根执行，使用[仅仿真的公开夹具](../scripts/fixtures/limit-once.js)，不需要官方私库。先构建目标网关。示例只在新建的临时目录初始化并提交一个本机来源，无远端。

```bash
set -eu
(cd backend && make build)
demo=$(mktemp -d)
node - "$demo" <<'NODE'
const fs = require('node:fs'), path = require('node:path');
const root = process.argv[2], name = 'limit-once';
const bytes = fs.readFileSync('scripts/fixtures/limit-once.js');
const digest = require('node:crypto').createHash('sha256').update(bytes).digest('hex');
const hash = 'sha256:' + digest, file = name + '/' + digest + '/' + name + '.js';
fs.mkdirSync(path.join(root, name, digest), { recursive: true });
fs.writeFileSync(path.join(root, file), bytes);
const write = (target, value) => fs.writeFileSync(path.join(root, target), JSON.stringify(value, null, 2) + '\n');
fs.writeFileSync(path.join(root, '.gitattributes'), '*.js -text\n/registry.json -text\n/marketplace.json -text\n');
write('marketplace.json', { name: 'Sample instruments' });
write('registry.json', { [name]: {
  hashes: { [hash]: { tag: '1.0.1', path: file, contract: 1 } },
  tags: { '1.0.1': hash, latest: hash }
}});
console.log(require('node:url').pathToFileURL(root).href, hash);
NODE
backend/bin/gateway validate --json "$demo"
git init -q --initial-branch=main "$demo"
git -C "$demo" add -- .gitattributes registry.json marketplace.json limit-once
git -C "$demo" -c user.name=Fixture -c user.email=fixture@example.invalid commit -m 'test: publish local strategy fixture'
git -C "$demo" rev-parse HEAD
```

校验接受目录或索引文件，例：`backend/bin/gateway validate "$demo/marketplace.json"`。退出码 **0** 为通过，**1** 为可检查但内容不合格，`--json` 返回 `valid` 与逐项的 `problems`；**2** 为参数错误或无法检查，诊断写入标准错误。命令读取工作区，包括尚未提交的变化；同步只读提交。[共用校验器](../backend/internal/app/lambda/js/distribution.go)检查格式、引用、摘要和兼容版本的语法，不执行脚本。它不是元数据或行为测试。若来源另有预检工具，也须用目标网关校验。

## 操作与审阅

先按[运行手册](operations.md#策略数据与私有来源)设置网关令牌和读取权限。用策略库的 **Git 来源** 添加地址，选择分支、标签或完整提交哈希。打开快照按名称、别名或摘要查找，查看原文和契约。以下是[控制 API](../frontend/frontend-api.yaml)的操作顺序，路径均相对 `/strategies/sources`。读取也需要令牌。每次独立操作（添加、同步、登记、移除）开始时都要[重新获取控制版本](control-plane.md#可核对的写入)，用作该操作的 `X-Meltica-Revision`。登记审阅和最终提交属于同一次操作，必须复用原版本。不要从添加开始沿用同一版本，也不要在提交前自动换新版本。

1. `GET` 返回订阅和支持的确切版本 `contracts`（当前为 1、2），`POST` 添加 `repositoryUrl` 和可选 `ref`。返回独立的来源 ID。添加不会验证远端存在。未同步时没有成功提交和同步时间。
2. `POST /{id}/sync` 传入看到的 `syncRevision`（初始 0）。同步仅读一个提交，不检出工作树或递归拉取子模块。成功替换该来源整份快照；普通读取或校验失败返回 422 和已更新的来源，保留原提交、时间和字节。每次已记录尝试递增版本。并发同源同步返回 409。
3. 读取 `GET /{id}/snapshot` 比较快照和网关清单。每个修订的 `contract` 必须在 `contracts` 列表中，已登记的还需要与 `registeredContract` 相同。不同的契约声明不能给同一固定哈希更换执行接口；要发布另一个执行版本，请使用新修订。同步后的 `commit` 是 Git 提交，不是脚本摘要。用 `GET /{id}/script` 按提交、名称及哈希核对原始字节。分段读取的所有请求都要带同一组三项，见[源码核对](strategy-runtime.md#源码核对)。来源失败但仍有旧快照时，明确审阅所用旧提交。
4. `POST /{id}/review` 传 `commit`、`syncRevision`、`registryRevision`、选中的 `revisions: [{name,hash}]` 及可选的 `moveLatest` 名称数组。核对新版本、首次名称绑定、实际移动和保留的别名、可能在刷新时切换的实例，包括已停止的。首次登记某名称须选中其 latest；选历史版本不会暗中带入其他脚本。已占用的非 latest 别名不会被来源覆盖。既有哈希保留原版本和来历。
5. `POST /{id}/register` 使用同一选择、原控制版本和返回的 `key`。这一步会执行模块顶层初始化以核对所选元数据。版本过期、名称冲突或契约不兼容时，重新读回并审阅，不自动改选或重试。超时先比较清单版本、哈希和别名；不能只看通知判断是否写入。登记不刷新、不改实例。下一步是单独的[刷新与实例操作](strategy-runtime.md#登记与启用)。
6. `DELETE /{id}?syncRevision=…` 只删除订阅和可替换快照。发布者以地址和解析后的引用区分；同名策略不能交给另一来源，即使旧来源或脚本已移除。可以重新添加相同地址和引用，或从操作台上传本地新修订。删除来源不是撤销已登记程序。

[架构决定](adr/0005-strategy-sources.md) · [原文与回执测试](../frontend/tests/TC_030_strategy_sources.test.ts)
