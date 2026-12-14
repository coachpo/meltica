# 运行与恢复

## 本地联调

在仓库根目录用两个 Bash 终端操作。使用本机 Docker、Git、Go 1.25、Node.js 24 和 [锁定的 pnpm](../frontend/package.json)。先确认 8880 与 3000 空闲。下例使用新的容器、随机数据库口令和空注册表；不要在有账户配置的数据库上演练。拉取镜像和依赖需要网络。

**终端一**：输入一个仅供本次测试的非空网关令牌。输入不回显；在界面的“访问授权”中使用同一值。不要输入交易所密钥。网关把新注册表写在本次临时目录中。

```bash
(
set -eu
umask 077
mkdir -p .omo
scratch=$(mktemp -d .omo/local.XXXXXXXX)
mkdir -p "$scratch/backend/config"
cp backend/config/app.yaml "$scratch/backend/config/"
printf 'Gateway registry: %s/backend/data/strategies\n' "$scratch"
POSTGRES_PASSWORD=$(openssl rand -hex 24)
export POSTGRES_PASSWORD
pg_id=$(docker run --rm -d -e POSTGRES_PASSWORD -e POSTGRES_DB=meltica \
  -p 127.0.0.1::5432 postgres:16-alpine)
trap 'docker stop "$pg_id" >/dev/null' EXIT
printf 'Disposable container: %s\n' "$pg_id"
export DATABASE_URL="postgres://postgres:$POSTGRES_PASSWORD@$(docker port "$pg_id" 5432/tcp)/meltica?sslmode=disable"
for n in $(seq 1 60); do
  if docker exec "$pg_id" pg_isready -q -h 127.0.0.1 -U postgres -d meltica; then break; fi
  sleep 1
done
docker exec "$pg_id" pg_isready -h 127.0.0.1 -U postgres -d meltica
read -rs -p 'Local gateway token: ' MELTICA_API_AUTH_TOKEN
printf '\n'
test -n "$MELTICA_API_AUTH_TOKEN"
export MELTICA_API_AUTH_TOKEN
(cd backend && OTEL_ENABLED=false make run CONFIG_FILE="../$scratch/backend/config/app.yaml")
)
```

**终端二**：在网关出现 `control API listening` 后核对目录。新注册表的模块数应为 0，新库也没有交易连接。带网关令牌时可查看受保护的本地台账，划转仍然关闭。

```bash
curl -fsS http://127.0.0.1:8880/strategies/modules | node -e '
let s="";process.stdin.on("data",c=>s+=c).on("end",()=>console.log(JSON.parse(s).total))'
curl -fsS http://127.0.0.1:8880/transfers/status
cd frontend
pnpm install --frozen-lockfile
NEXT_PUBLIC_API_URL=http://127.0.0.1:8880 pnpm build
HOSTNAME=127.0.0.1 PORT=3000 pnpm start
```

打开[本地操作台](http://127.0.0.1:3000)，先[添加来源](#添加官方来源)或上传脚本并刷新，在“策略库”检查已加载版本。按[公开夹具验收](market-lab-e2e.md#仅用公开仓库复现)运行不需要官方仓库和交易账户的例子。只想测试界面交互时，[控制台验收](control-plane-e2e.md)自带隔离的后端，不需要终端一。

关闭时先停止采集和模拟盘并核对最终状态，再用 Ctrl+C 退出控制台和网关。上面的子 Shell 退出即停止并移除**本次临时数据库**，其中的行情、报告和台账随之丢失。若异常中断，按启动时的容器 ID 和输出目录核对遗留资源；仅在不再需要时清理本次临时目录。要跨会话保留结果，请改用自己的本地 PostgreSQL 与[网关配置](../backend/README.md#启动网关)。

### 在同一临时库复核重启

只在上述新建的空环境中执行。把终端一最末的 `(cd backend && … make run …)` 一行替换为以下代码，保留外层子 Shell 和容器清理。不要退出这个 Shell。这段代码在同一临时库和注册表上正常启动两次，每次只停止本轮仍在运行的子进程。它覆盖一次正常重启，不执行[异常退出验收](market-lab-e2e.md#干净环境与两次重启)。

```bash
(
cd backend
make build
for pass in 1 2; do
  OTEL_ENABLED=false ./bin/gateway -config "../$scratch/backend/config/app.yaml" &
  gateway_pid=$!
  printf 'Local gateway %s, PID %s. Press Enter to stop it.\n' "$pass" "$gateway_pid"
  read -r reply || reply=quit
  if jobs -pr | grep -Fxq "$gateway_pid"; then
    kill -TERM "$gateway_pid"
  fi
  wait "$gateway_pid"
  if [ "$reply" = quit ]; then break; fi
done
)
```

1. 第一次看到 `control API listening` 后，在另一个终端从仓库根执行[本机 Git 示例](strategy-marketplace.md#本机制作与验证)。网关和示例来源须能访问同一目录。用“策略库 → Git 来源”添加输出的 `file:///` 地址，引用 `main`，同步。比对来源提交，浏览并登记 `limit-once`，回到库中另行刷新。确认契约 1、修订哈希和版本标签。
2. 按[公开样本](market-lab-e2e.md#仅用公开仓库复现)运行历史、录制和模拟盘，记录任务与报告 ID。对该夹具，`history`、`paper` 和可选的 `month` 都要加 `--limit-once <限价>`；`capture` 不带这个参数。`history` 产生两份对照报告，`capture` 不生成仿真报告，`paper` 产生一份。`month` 是可选的长段检查，另增两份。确认采集和模拟盘都已停止、保存已完成。
3. 可选：从“交易连接 → 添加连接”分别选择 Binance 和 OKX；只用公开行情，凭据留空。新建连接默认不启动。逐一点击“启动连接”并确认，等到“运行中”和标的目录就绪。
4. 若已执行上一步，在“策略实例 → 创建实例”中，每次只选其中一个运行中的连接。策略选 `limit-once`，版本跟随方式选“固定哈希”下的已验版本。填入字符串 `size` 为 `0.002`、`limit` 为 `48000`；大目录需先输入至少两个字符，搜索并勾选网关标的 `BTC-USDT`。核对“只演练”、版本和范围，确认创建后仍须单独启动。此夹具不声明[跨连接处理](strategy-authoring.md#回调与状态)，不会在网关实例内模拟成交。记录两份原归属，先停实例再停连接。
5. 在终端一按回车。应先看到 `shutdown completed`，第二次就绪后核对模块与原哈希、连接未自启、停止实例的归属和停单状态。用原报告 ID 运行 [`bars`](market-lab-e2e.md#按已保存的回测核对) 和 [`trace`](market-lab-e2e.md#用归档复核模拟成交)，对照时间、成交、余额、持仓和净盈亏。再次按回车结束并删除本次临时库。提前结束输入 `quit` 并回车。

## 策略数据与私有来源

三份网关配置均把 `strategies.directory` 设为 `../data/strategies`，相对于 YAML 文件解析，默认落在 `backend/data/strategies/`。上面隔离示例则在临时目录内。网关自行创建空清单；非空目录丢失清单、摘要不符或契约不兼容都会阻断启动。目录只供这个网关写入，不能指向 Git 检出。保留完整目录，包括内容哈希子目录与记录名称归属的清单。授予网关进程读写、目录锁和原子重命名权限。

### 添加官方来源

1. 在运行网关的环境用 `git --version` 确认 Git 可用。构建不会把 Git 或 SSH 客户端打包到网关程序。校验本机目录、启动、恢复、刷新和执行已登记脚本都不访问 Git 或来源仓库。网关启动仍需 PostgreSQL，并可能启动配置中的交易连接。
2. 打开“策略库 → Git 来源”，在“访问授权”中输入**本地网关令牌**。官方来源是[私有仓库](https://github.com/coachpo/meltica-strategies)。使用 `git@github.com:coachpo/meltica-strategies.git`。首次绑定时就决定引用：持续跟踪分支用 `main`，在全新的独立数据目录复现已验收发行内容可选 `refs/tags/v1`。`v1` 固定首版；要同时使用契约 2 的显式报价修订，选 `main`，同步后核对[报价修订](market-lab-e2e.md#价格步长与脚本契约)。不要把同一仓库的不同引用当成可以混用的发布者。没有该仓库权限可按[本机示例](strategy-marketplace.md#本机制作与验证)创建独立的 file 来源，或使用本地上传。
3. 添加只保存地址。再点“同步”，核对解析出的引用、实际 commit、时间和错误。如果短名同时是分支与标签，指定 `refs/heads/…` 或 `refs/tags/…` 重新添加。检查文件及[契约](strategy-authoring.md)后选择修订，核对首次名称绑定、别名和实例影响再登记。回到策略库单独刷新，确认已加载的哈希再创建实例。默认停止和试运行不等于代码可信；不运行未经审查的脚本。

### 配置网关的 Git 访问

Git 是网关进程的客户端，不是浏览器的客户端。SSH 使用运行网关的身份和已核实的主机密钥；只向 SSH 拉取透传 `SSH_AUTH_SOCK`、`GIT_SSH_COMMAND` 和 `GIT_SSH`，不继承一般的 Git 配置环境。使用已有的、允许读取相应仓库的非交互身份。信任未知主机或需要交互解锁时会失败；先在网关所在环境核实主机和授权，不要停用主机校验。

对 HTTPS，使用只面向目标主机和仓库的[凭据助手](https://git-scm.com/docs/gitcredentials)。`strategies.marketplaceGitConfig` 留空时不读服务用户的全局配置，也不读系统 Git 配置；需要时在网关的私有 YAML 中填专用配置路径，例如与 YAML 同目录的 `marketplace.gitconfig`。设为仅读者可读，不将口令、令牌、密钥写入地址或配置示例。该文件可以指向既有的非交互助手；不要引用来源仓库内的配置文件。常见的“终端能拉、网关不能拉”是助手依赖终端会话、全局配置或未转交的环境变量。Git 配置的作用域见 [Git 文档](https://git-scm.com/docs/git-config)。

只有显式同步会读取 Git。同步在临时裸库中浅取一个提交；远端错误及助手输出不会原样转发。地址、引用或权限错误时，检查上次成功提交和同步版本。不论来源是否可达，已登记脚本都以本机清单为准。移除订阅既不会停止策略，也不能撤销代码的执行许可；要停用必须单独停止并检查实例。只授予可信操作员网关令牌：该权限包括请求网关读取其可访问的 Git 来源和登记第三方代码。

## 升级与恢复

1. **盘点**：冻结配置写入，核对当前网关和控制台版本、注册表、每个实例的实际哈希、脚本契约与范围、运行状态、订单占用、资金划转回执及未完成任务。切换维护中的交易系统前显式停单并确认保存，核对需要保持停止的实例已逐项停止。进程可能在 API 就绪前启动配置连接和恢复先前运行的实例，不能等重启后再停单。等在途动作落定；停单不撤单、不平仓，也不禁止人工划转。
2. **建立恢复点**：对需保留的环境，协调数据库快照或可验证的时间点恢复、配套二进制、控制台构建、配置、凭据来源和注册表副本。单独的上下文 JSON 不包含账户凭据、源码、账本、停单锁、历史行情和仿真报告。若某个已固定版本的源码缺失，先从原注册表找回或明确选择新定义，不把 latest 当替代品。
3. **切换**：停止旧网关并核对有序退出；按[数据库手册](../backend/docs/operations.md#迁移)确认目标与迁移版本。先备齐同版策略及配置，升级数据库，再启动唯一写入网关。核对 API、策略哈希、未决订单、余额来源、私有回报和对账结果。最后切换[操作台构建](../frontend/README.md#构建与运行)，重新审阅每个需启动的实例，确认停单版本及配置后才恢复下单。
4. **回退**：切断新写入，先核实外部已经发生的订单及划转。只有旧应用能读当前库和清单时才仅回退应用；否则采用已验证的配套恢复点或修正迁移。恢复快照不会撤销交易所写入；按原订单和请求 ID 核对差异，结果不明时保留占用，不重复发送。核对账本、定义、运行状态和请求结果均一致后才恢复服务。
5. **下线**：停止入口和任务，等网关完成事件交接及风控检查点保存，按需要保留订单凭证、原策略和回放输入。关闭旧实例不能证明远端余额或订单已终结。

旧配置迁入时移除 `strategies.requireRegistry`，在配套目录中使用显式声明契约和来历的清单。旧库有已固定实例时，使用配套的完整网关注册表，或先在隔离空库及新目录中从来源登记所需的原始修订。逐项核对**内容摘要、清单版本标签和脚本契约**，再停掉准备网关，切换到需恢复的数据库。

旧快照已经固定哈希但没有记录脚本契约时，按[契约 1 恢复](strategy-runtime.md#清单目录与固定版本)。重建这类注册表须用声明相同契约的来源，不能向空库重新上传同样的字节代替：控制台首次上传按契约 2 登记，哈希相同也会因契约不符而拒绝恢复。缺失内容必须从已核实的归档或发布者找回；不能靠新同名脚本、直接复用仓库检出或重写实例哈希解决。数据库迁移 0017 的下迁会丢失订阅与来源快照，不会回退已登记文件。

## 接入非本机环境前

当前证据只覆盖本机。仓库没有受管的生产部署入口。以下是工程条件，不是对任何目标的发布授权。

- **访问边界**：网关直接提供 HTTP；共享 Bearer 令牌不是按用户授权。部分读取包括配置摘要、策略源码和仿真报告，不应公开暴露。接入前补齐传输加密、读写隔离、身份与可追溯的操作记录；在实际入口验证未授权读写被拒、浏览器来源精确匹配且日志不含机密。
- **秘密与存储**：配置中的连接凭据可按原值写入 PostgreSQL；输出脱敏不等于库内加密。先落实受控存储、备份访问、轮换及失效后的恢复，使用隔离测试账户验证旧凭据不再生效、新凭据不会被旧确认引用。
- **恢复与容量**：验证单写者交接、数据保留、磁盘告警、迁移恢复和长时间断线。行情、报告与事件表会增长；不能以删除未决事件、订单或交易历史来消除积压。新写入者必须能核对停单、原订单归属及未决资金动作。
- **交易与划转**：有真实资金影响的通道只经过本地替身验证。每个要启用的账户模式都需独立核实权限、交易规则、超时结果、断线回报及异常对账；没有足够证据时只使用公开行情和本地仿真。浏览器测试不能代替交易所认证通道验收。

网关诊断和遥测入口见[网关运维](../backend/docs/operations.md)；审批失败与备份导入见[控制与恢复](control-plane.md)。
