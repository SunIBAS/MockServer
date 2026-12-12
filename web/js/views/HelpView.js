import { state, actions } from '../store.js';

const { ref, onMounted, onBeforeUnmount } = window.Vue;

const SECTIONS = [
  { id: 'start', label: '快速开始' },
  { id: 'concepts', label: '核心概念' },
  { id: 'samples', label: '内置测试样例' },
  { id: 'variables', label: '变量与缓存 Key' },
  { id: 'cache', label: '缓存、SSE 与版本' },
  { id: 'pack', label: '导入导出' },
  { id: 'ws', label: 'WebSocket 回放' },
  { id: 'cors', label: '跨域（CORS）' },
  { id: 'faq', label: '常见问题' },
];

const SAMPLES = [
  {
    id: 'json',
    method: 'GET',
    path: '/redirect/mock/json',
    title: 'JSON 缓存',
    rule: '内置 · JSON 缓存（GET /json）',
    upstream: 'GET http://builtin.mock/json',
    cache: '普通模式 · 缓存 300 秒',
    desc: '最小可用的缓存示例：第一次请求回源并写入缓存，TTL 内再次请求直接回放同一条记录。',
    curl: 'curl -i http://127.0.0.1:8080/redirect/mock/json',
    points: [
      '响应头 X-Cache 第一次为 MISS，之后为 HIT；X-Cache-Key 是本次缓存键。',
      '响应体包含 message、method、path、query、generated_at、nonce。命中缓存时 nonce 不变，可用来确认没有回源。',
      '在「缓存」页清空该规则的缓存后，再次请求会重新回源并生成新的 nonce。',
      '规则要点：普通模式 + 开启缓存 + TTL 300 秒，上游地址固定为 http://builtin.mock/json。',
    ],
    response: `{
  "message": "hello from builtin.mock",
  "method": "GET",
  "path": "/json",
  "query": {},
  "generated_at": "2026-10-28T08:00:00.000000Z",
  "nonce": "18f2c1d9a0b"
}`,
  },
  {
    id: 'echo-get',
    method: 'GET',
    path: '/redirect/mock/echo?foo=bar',
    title: '回显请求（GET）',
    rule: '内置 · 回显请求（GET /echo）',
    upstream: 'GET http://builtin.mock/echo?foo=bar',
    cache: '普通模式 · 不缓存',
    desc: '把客户端发来的方法、路径、查询参数和请求头原样回显，适合确认透传与变量重排结果。',
    curl: `curl -i "http://127.0.0.1:8080/redirect/mock/echo?foo=bar" \\
  -H "X-Trace: demo"`,
    points: [
      '规则开启「透传查询参数」，所以 ?foo=bar 会原样出现在上游请求与响应中。',
      '请求头里的 Authorization、Cookie、X-Api-Key 等敏感头会显示为 <redacted>，不会泄露到响应里。',
      '响应固定包含 X-Builtin: 1，表示由内置上游处理。',
      '关闭缓存，因此每次请求都是实时的。',
    ],
    response: `{
  "method": "GET",
  "path": "/echo",
  "query": { "foo": ["bar"] },
  "headers": { "X-Trace": "demo", "User-Agent": "curl/..." },
  "body": "",
  "body_bytes": 0,
  "content_type": "",
  "received_at": "2026-10-28T08:00:00.000000Z"
}`,
  },
  {
    id: 'echo-post',
    method: 'POST',
    path: '/redirect/mock/echo',
    title: '回显请求体（POST）',
    rule: '内置 · 回显请求体（POST /echo）',
    upstream: 'POST http://builtin.mock/echo（Body 透传）',
    cache: '普通模式 · 不缓存',
    desc: '把客户端请求体透传到上游并回显，用于验证 JSON / 表单 / 文本 Body 的转发。',
    curl: `curl -i -X POST http://127.0.0.1:8080/redirect/mock/echo \\
  -H "Content-Type: application/json" \\
  -d '{"hello":"world","n":1}'`,
    points: [
      '规则的上游 Body 使用「透传」模式，客户端 Body 原样发送到内置上游。',
      '合法 JSON 会额外给出 body_json 字段，便于直接查看结构。',
      '响应中的 body 是原始字符串，body_bytes 是字节数。',
    ],
    response: `{
  "method": "POST",
  "path": "/echo",
  "query": {},
  "headers": { "Content-Type": "application/json" },
  "body": "{\\"hello\\":\\"world\\",\\"n\\":1}",
  "body_bytes": 22,
  "content_type": "application/json",
  "body_json": { "hello": "world", "n": 1 }
}`,
  },
  {
    id: 'sse',
    method: 'GET',
    path: '/redirect/mock/sse',
    title: 'SSE 流式事件',
    rule: '内置 · SSE 流（GET /sse）',
    upstream: 'GET http://builtin.mock/sse?count=5&delay=300',
    cache: '普通模式 · 永久缓存 · 按原间隔回放',
    desc: '首次请求边转发边录制上游 SSE，结束后写入缓存；之后命中缓存时按录制的时间间隔重放。',
    curl: 'curl -N http://127.0.0.1:8080/redirect/mock/sse',
    points: [
      '事件格式：event: message、id: 1..5、data 为 JSON（seq / of / text / ts），每 300ms 一条。',
      '首次请求 X-Cache: MISS，X-SSE-Cache 标出缓存状态；录制完成后再次请求会按原间隔回放，内容完全一致。',
      '规则里 count=5、delay=300 是固定上游参数，即使请求 /redirect/mock/sse?count=2 也不会改变上游参数。',
      '回放模式在规则编辑器的「SSE」区域选择：按原事件间隔（interval）或尽快连续发送（burst）。',
      '浏览器 EventSource 只能发 GET；用 curl 时加 -N 关闭缓冲才能看到逐条输出。',
    ],
    response: `event: message
id: 1
data: {"seq":1,"of":5,"text":"第 1/5 条内置事件","ts":"..."}

event: message
id: 2
data: {"seq":2,"of":5,"text":"第 2/5 条内置事件","ts":"..."}`,
  },
  {
    id: 'status',
    method: 'GET',
    path: '/redirect/mock/status/404',
    title: '状态码与路径变量',
    rule: '内置 · 状态码（GET /status/{code}）',
    upstream: 'GET http://builtin.mock/status?code=${code}',
    cache: '普通模式 · 缓存 300 秒 · 仅缓存 200/404',
    desc: '演示路径变量 ${code}：本地路径 /status/${code} 捕获的值会同时用于上游查询参数和缓存 Key。',
    curl: `curl -i http://127.0.0.1:8080/redirect/mock/status/404
curl -i http://127.0.0.1:8080/redirect/mock/status/200`,
    points: [
      '规则示例值 code=404，所以在规则页点「生成试用请求」会自动填入 404。',
      '缓存状态码列表为 200 与 404：只有这两种响应会写入缓存，其他状态码每次都会回源。',
      '路径变量参与缓存 Key，因此 /status/200 与 /status/404 是两条独立缓存。',
      '内置上游对 204/304 返回空 Body，其他状态码返回 {"status":code,"reason":"..."}。',
    ],
    response: `HTTP/1.1 404 Not Found
Content-Type: application/json; charset=utf-8
X-Builtin: 1
X-Cache: MISS

{
  "status": 404,
  "reason": "Not Found"
}`,
  },
  {
    id: 'delay',
    method: 'GET',
    path: '/redirect/mock/delay',
    title: '慢响应',
    rule: '内置 · 慢响应（GET /delay）',
    upstream: 'GET http://builtin.mock/delay?ms=800',
    cache: '普通模式 · 不缓存',
    desc: '让上游固定等待 800ms，用来观察调试台的耗时、取消请求以及超时与兜底行为。',
    curl: 'curl -i -w "\\n耗时 %{time_total}s\\n" http://127.0.0.1:8080/redirect/mock/delay',
    points: [
      'ms 参数在规则里固定为 800，可在规则编辑器修改；内置上游允许 0-10000。',
      '客户端提前断开时，内置上游会以 499 结束并停止等待。',
      '默认上游超时是 30 秒；把 ms 调大并配合失败默认响应可以演示超时兜底。',
    ],
    response: `{
  "delayed_ms": 800,
  "finished_at": "2026-10-28T08:00:00.800000Z",
  "request_path": "/delay"
}`,
  },
  {
    id: 'binary',
    method: 'GET',
    path: '/redirect/mock/binary',
    title: '二进制响应',
    rule: '内置 · 二进制响应（GET /binary）',
    upstream: 'GET http://builtin.mock/binary',
    cache: '普通模式 · 缓存 600 秒',
    desc: '返回 256 字节的 application/octet-stream，用来验证非文本响应、下载头与缓存编辑的限制。',
    curl: 'curl -o builtin.bin -D - http://127.0.0.1:8080/redirect/mock/binary',
    points: [
      '字节内容为 0x00-0xFF，响应头包含 Content-Disposition: attachment; filename="builtin.bin"。',
      'X-Builtin-Preview 是前 16 字节的 Base64，便于不解包就能确认内容。',
      '缓存页对二进制 Body 只允许用「替换文件」整体替换，不提供文本编辑。',
    ],
    response: `HTTP/1.1 200 OK
Content-Type: application/octet-stream
Content-Disposition: attachment; filename="builtin.bin"
X-Builtin-Preview: AAECAwQFBgcICQoLDA0ODw==
X-Cache: MISS`,
  },
  {
    id: 'ws',
    method: 'GET',
    path: '/redirect/mock/ws',
    title: 'WebSocket 对话',
    rule: '内置 · WebSocket 对话（GET /ws）',
    upstream: '不连接上游（本地回放）',
    cache: '普通模式 · 不缓存',
    desc: '握手成功后立即推送欢迎帧；客户端发送 hi 或 hello 会触发两段预设回复。',
    curl: `npx wscat -c ws://127.0.0.1:8080/redirect/mock/ws
> hi
> hello`,
    points: [
      '握手固定为 GET，路径匹配与普通 HTTP 规则一致；本样例路径是 /redirect/mock/ws。',
      '开场主动推送：{"type":"welcome","text":"连接成功：发送 hi 或 hello"}。',
      '对话组「问候」匹配完全相同的 hi，依次发送 greeting 和 hint（第二帧延迟 150ms）。',
      '对话组「包含 hello」匹配包含 hello 的消息，依次发送 reply 和 bye（第二帧延迟 200ms）。',
      '重复发送同一条消息总是从第一帧重新播放，不保留上下文；先匹配到的对话组生效。',
    ],
    response: `# 发送 hi
{"type":"greeting","text":"你好，我是内置 WebSocket 上游"}
{"type":"hint","text":"发送 hello 试试"}

# 发送 hello
{"type":"reply","text":"Hello! 这是第二组对话"}
{"type":"bye","text":"发送 hi 可重新开始"}`,
  },
  {
    id: 'intercept',
    method: 'GET',
    path: '/redirect/mock/intercept',
    title: '拦截模式',
    rule: '内置 · 拦截模式（GET /intercept）',
    upstream: 'GET http://builtin.mock/json（拦截模式下不会回源）',
    cache: '拦截模式 · 缓存 600 秒 · 默认响应 200',
    desc: '拦截模式只读缓存、绝不回源；未命中时返回规则里的失败默认响应。',
    curl: 'curl -i http://127.0.0.1:8080/redirect/mock/intercept',
    points: [
      '因为拦截模式不访问上游，这个样例第一次调用一定返回默认响应 {"source":"fallback",...}，日志显示 FALLBACK。',
      '想观察 HIT：把规则临时切到「普通模式」，调用一次生成缓存，再切回「拦截模式」，再次调用即可命中缓存。',
      '缓存过期或不存在时同样返回默认响应；若没有配置默认响应则返回 502。',
      '默认响应的状态码、Headers、Body 全部来自规则中的「失败默认响应」。',
    ],
    response: `HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
X-Cache: FALLBACK

{
  "source": "fallback",
  "message": "拦截模式未命中缓存时的默认响应"
}`,
  },
  {
    id: 'fail',
    method: 'GET',
    path: '/redirect/mock/fail',
    title: '失败默认响应',
    rule: '内置 · 失败默认响应（GET /fail）',
    upstream: 'GET http://builtin.mock/status?code=500',
    cache: '普通模式 · 不缓存 · 默认响应 200',
    desc: '上游固定返回 500，规则启用失败默认响应，因此客户端拿到的是默认响应而不是错误。',
    curl: 'curl -i http://127.0.0.1:8080/redirect/mock/fail',
    points: [
      '触发条件：回源失败、上游返回 5xx、拦截未命中缓存、缓存本身是 5xx。',
      '默认响应可以自定义状态码、Content-Type、Headers 与 Body；这里配置成 200 + JSON。',
      '日志状态为 FALLBACK，并记录「上游返回 500」的原因，便于区分真实响应与兜底响应。',
      '未启用默认响应时，同类失败直接返回 502。',
    ],
    response: `HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
X-Cache: FALLBACK

{
  "source": "fallback",
  "message": "上游返回 500，已使用默认响应兜底"
}`,
  },
];

export default {
  name: 'HelpView',
  setup() {
    const active = ref('start');
    let observer = null;

    function jump(id) {
      active.value = id;
      const el = document.getElementById('help-' + id);
      if (el) el.scrollIntoView({ behavior: 'smooth', block: 'start' });
    }
    function goRules() {
      actions.navigate('/rules');
    }
    function goConsole() {
      actions.navigate('/console');
    }
    async function trySample(s) {
      if (!state.rulesLoaded) await actions.loadRules({ silent: true });
      const rule = (state.rules || []).find(r => r.name === s.rule);
      if (!rule) {
        actions.notify('没有找到该内置样例，可能被重命名或所在分组被修改', 'error', 4200);
        return;
      }
      await actions.fillConsoleFromRule(rule);
    }
    function copyCurl(text) {
      actions.copyToClipboard(text, 'cURL');
    }

    onMounted(() => {
      if (!state.rulesLoaded) actions.loadRules({ silent: true });
      if (!state.groupsLoaded) actions.loadGroups({ silent: true });
      if (typeof IntersectionObserver === 'function') {
        observer = new IntersectionObserver((entries) => {
          const visible = entries.filter(e => e.isIntersecting)
            .sort((a, b) => a.boundingClientRect.top - b.boundingClientRect.top);
          if (visible[0]) active.value = visible[0].target.id.replace('help-', '');
        }, { rootMargin: '-15% 0px -70% 0px', threshold: 0 });
        for (const s of SECTIONS) {
          const el = document.getElementById('help-' + s.id);
          if (el) observer.observe(el);
        }
      }
    });
    onBeforeUnmount(() => {
      if (observer) observer.disconnect();
      observer = null;
    });

    return {
      state, actions, SECTIONS, SAMPLES, active,
      jump, goRules, goConsole, trySample, copyCurl,
    };
  },
  template: `
  <div class="view help-view">
    <header class="view-head">
      <div>
        <span class="eyebrow">使用说明与内置样例</span>
        <h2>帮助</h2>
        <p>从入口规则、变量与缓存，到 SSE / WebSocket 回放；文末列出全部内置测试接口的调用方式与返回说明。</p>
      </div>
      <div class="view-actions">
        <button class="btn" @click="goRules"><icon name="rules" :size="16"/>打开规则</button>
        <button class="btn btn-primary" @click="goConsole"><icon name="console" :size="16"/>打开调试台</button>
      </div>
    </header>

    <div class="help-layout">
      <aside class="help-nav card">
        <span class="eyebrow">目录</span>
        <button v-for="s in SECTIONS" :key="s.id" type="button" class="help-nav-item"
          :class="{ active: active === s.id }" @click="jump(s.id)">{{ s.label }}</button>
      </aside>

      <div class="help-body">
        <section id="help-start" class="card help-section">
          <header class="help-section-head">
            <div>
              <span class="eyebrow">三步跑通</span>
              <h3>快速开始</h3>
            </div>
          </header>
          <ol class="help-steps">
            <li>
              <strong>建分组</strong>
              <p>在「规则」页点「新建分组」，分组标识会成为入口前缀，例如 <code class="mono">chongqing</code> 对应 <code class="mono">/redirect/chongqing</code>。</p>
            </li>
            <li>
              <strong>建规则</strong>
              <p>在分组内新建规则，填写本地路径（如 <code class="mono">/api/user</code>）和上游地址。规则决定方法映射、变量捕获、缓存策略与失败兜底。新建时可先选模板（JSON 接口缓存、带路径变量、POST + JSON），也可以把上游请求的 URL 或 cURL 直接粘贴到编辑器的「快速写入」。</p>
            </li>
            <li>
              <strong>发送请求</strong>
              <p>在「调试台」发送 <code class="mono">/redirect/{分组标识}{规则路径}</code>，或者在代码里直接请求同一地址。响应会标记 HIT / MISS / PASSTHROUGH / FALLBACK。</p>
            </li>
          </ol>
          <div class="help-callout soft">
            <icon name="shield" :size="16"/>
            <span>让局域网访问时（<code class="mono">start-lan.bat</code> 或 <code class="mono">-addr 0.0.0.0:8080</code>）请先设置管理令牌 <code class="mono">MOCK_ADMIN_TOKEN</code>，否则同网络内任何人都能修改规则与查看缓存。设置后首次打开本页会要求输入令牌，输入后浏览器会记住。管理接口的写操作只接受同源请求，其他网站无法借浏览器改规则或清缓存；命令行与脚本不受影响。</span>
          </div>
          <div class="help-callout">
            <icon name="zap" :size="16"/>
            <span>首次启动会自动创建分组「内置测试样例」（标识 <code class="mono">mock</code>）和 10 条演示规则，可直接调用 <code class="mono">/redirect/mock/...</code> 测试。</span>
            <button class="btn btn-sm" @click="jump('samples')">查看样例</button>
          </div>
        </section>

        <section id="help-concepts" class="card help-section">
          <header class="help-section-head">
            <div>
              <span class="eyebrow">数据模型</span>
              <h3>核心概念</h3>
            </div>
          </header>
          <div class="help-concept-grid">
            <article>
              <h4>分组 · 入口命名空间</h4>
              <p>每条规则必须归属一个分组。对外入口统一为 <code class="mono">/redirect/{分组标识}{规则路径}</code>，分组标识只能使用小写字母、数字和中划线。</p>
            </article>
            <article>
              <h4>规则 · 匹配与转发</h4>
              <p>规则由「本服务请求」和「上游请求」两部分组成：本服务侧负责匹配与捕获变量，上游侧负责用变量拼出真实请求。只有本服务方法与路径都匹配时才会命中。规则列表的复制按钮会保留全部配置生成副本（不复制缓存）；复制时弹窗会预填源地址，必须改成不同的上游 URL 才能创建。</p>
            </article>
            <article>
              <h4>运行模式</h4>
              <p><strong>普通</strong>：缓存优先，未命中回源。<strong>透传</strong>：每次回源并刷新缓存。<strong>拦截</strong>：只读缓存，绝不回源，未命中走默认响应。</p>
            </article>
            <article>
              <h4>缓存键</h4>
              <p>开启缓存后，缓存 Key 由规则、路径变量、选中的请求字段等组成。Key 中任一来源不同都会形成独立条目；未选中来源的请求不会互相干扰。</p>
            </article>
            <article>
              <h4>优先级</h4>
              <p>同一请求命中多条规则时，优先级数值小的先匹配（内置样例使用 10-19）。启用与停用开关不会删除规则。</p>
            </article>
            <article>
              <h4>失败默认响应</h4>
              <p>每条规则可配置一份兜底响应，覆盖回源失败、上游 5xx、拦截未命中和缓存 5xx；未配置时直接返回 502。</p>
            </article>
          </div>
        </section>

        <section id="help-samples" class="card help-section">
          <header class="help-section-head">
            <div>
              <span class="eyebrow">分组 /redirect/mock</span>
              <h3>内置测试样例</h3>
              <p>以下规则由服务启动时写入，标记为「内置」，不允许删除，但可以停用或修改参数。上游使用虚拟域名 <code class="mono">builtin.mock</code>，在进程内被接管，不占用额外端口。</p>
            </div>
            <button class="btn btn-sm" @click="goRules"><icon name="rules" :size="14"/>在规则页查看</button>
          </header>
          <div class="help-callout soft">
            <icon name="info" :size="16"/>
            <span>示例默认假设服务监听 <code class="mono">127.0.0.1:8080</code>；如用 <code class="mono">-addr</code> 改过端口，请替换下面的主机与端口。每个卡片右上角的「试用」会把对应规则填入调试台。</span>
          </div>

          <div class="help-sample-grid">
            <article v-for="s in SAMPLES" :key="s.id" class="help-sample">
              <header class="help-sample-head">
                <method-badge :method="s.method"/>
                <code class="mono help-sample-path">{{ s.path }}</code>
                <span class="toolbar-spacer"></span>
                <button class="btn btn-sm btn-ghost" @click="trySample(s)"><icon name="play" :size="13"/>试用</button>
              </header>
              <h4>{{ s.title }}</h4>
              <p class="help-sample-desc">{{ s.desc }}</p>
              <div class="help-kv"><span>规则</span><code class="mono">{{ s.rule }}</code></div>
              <div class="help-kv"><span>上游</span><code class="mono">{{ s.upstream }}</code></div>
              <div class="help-kv"><span>策略</span><span>{{ s.cache }}</span></div>
              <ul class="help-points">
                <li v-for="(p, i) in s.points" :key="i">{{ p }}</li>
              </ul>
              <div class="help-code-row">
                <code class="help-code mono">{{ s.curl }}</code>
                <button class="btn btn-ghost btn-icon btn-sm" title="复制 cURL" @click="copyCurl(s.curl)"><icon name="copy" :size="14"/></button>
              </div>
              <details class="help-response">
                <summary>示例响应</summary>
                <pre class="help-pre">{{ s.response }}</pre>
              </details>
            </article>
          </div>
        </section>

        <section id="help-variables" class="card help-section">
          <header class="help-section-head">
            <div>
              <span class="eyebrow">\${变量}</span>
              <h3>变量与缓存 Key</h3>
            </div>
          </header>
          <div class="help-rich">
            <p>统一使用 <code class="mono">\${变量名}</code> 语法。变量必须在本服务侧有捕获来源，才能在上游请求里使用，校验器会拦截缺失来源的引用。</p>
            <ul class="help-points">
              <li><strong>路径变量</strong>：本服务路径写成 <code class="mono">/api/\${id}</code>，请求 <code class="mono">/api/42</code> 时捕获 <code class="mono">id=42</code>。</li>
              <li><strong>查询 / Header / Body 字段</strong>：在映射表里声明来源字段，可设置「完全相同」「包含」「正则」「JSON 字段」等匹配方式。</li>
              <li><strong>仅匹配变量</strong>：勾选后变量只参与本服务侧匹配与缓存 Key，不发送到上游；适合鉴权头、租户标识等。</li>
              <li><strong>缓存 Key</strong>：在规则中选择哪些变量参与 Key。未选中的变量变化不会产生新的缓存条目。</li>
              <li><strong>路径通配</strong>：<code class="mono">\${*rest}</code> 捕获剩余路径，可用于前缀型入口。</li>
            </ul>
            <div class="help-callout">
              <icon name="info" :size="16"/>
              <span>规则编辑器的变量输入框支持自动补全；保存前会实时校验，底部状态栏会显示错误数量并定位到对应字段。</span>
            </div>
            <div class="help-callout soft">
              <icon name="key" :size="16"/>
              <span>
                <strong>常用做法：只让部分参数参与匹配。</strong>
                以底图瓦片为例，请求是 <code class="mono">/tiles?x=\${x}&amp;y=\${y}&amp;z=\${z}&amp;token=\${token}</code>，
                若希望「xyz 相同就共用缓存、token 只影响回源」，把「缓存 Key 组成」设为
                <code class="mono">method</code> + <code class="mono">query: x</code> + <code class="mono">query: y</code> + <code class="mono">query: z</code>，
                不要把 token 放进去：这样换 token 仍命中同一条缓存，只有 xyz 变化才回源。
                注意 token 失效不会自动反映（需清缓存或设 TTL）；上游若按 token 返回不同内容则不能这样共享。
              </span>
            </div>
          </div>
        </section>

        <section id="help-cache" class="card help-section">
          <header class="help-section-head">
            <div>
              <span class="eyebrow">响应存储</span>
              <h3>缓存、SSE 与版本</h3>
            </div>
          </header>
          <div class="help-rich">
            <ul class="help-points">
              <li><strong>默认策略</strong>：新建规则默认开启缓存且 TTL 为 0（永不过期）；可在规则编辑器中关闭或改成具体秒数。</li>
              <li><strong>查看与筛选</strong>：缓存页支持按规则、关键词筛选；规则下拉按分组归类，便于快速定位。</li>
              <li><strong>文本编辑</strong>：可直接修改状态码、Content-Type 与 Body；二进制或已截断的响应需要用「替换文件」上传完整内容。</li>
              <li><strong>SSE 事件编辑</strong>：按空行切分事件，可增删事件、调整等待毫秒数，并拖拽调整顺序；箭头按钮与拖拽等效。</li>
              <li><strong>版本（副本）</strong>：可从任意版本创建副本，分别编辑；列表顺序决定生效版本，支持「设为生效」与拖拽排序。</li>
              <li><strong>按新变量复制</strong>：在缓存详情底部修改命中变量，按规则重新计算 Key，并复制当前生效版本的响应。新 Key 已存在或无法还原原 Key 会被拒绝；鉴权 Header 变量需重新填写。</li>
              <li><strong>拖拽排序</strong>：版本列表与 SSE 事件都支持抓住左侧手柄拖动；键盘或触屏仍可使用上下箭头。</li>
            </ul>
            <div class="help-callout soft">
              <icon name="database" :size="16"/>
              <span>删除缓存条目或清空缓存后，下一次相同请求会重新回源。透传模式每次都会用新的上游响应覆盖当前生效版本。SSE 首次请求边转发边录制，流结束后才写入缓存，因此同一个 Key 的第一次一定是 MISS。</span>
            </div>
          </div>
        </section>

        <section id="help-pack" class="card help-section">
          <header class="help-section-head">
            <div>
              <span class="eyebrow">redirect.pack</span>
              <h3>导入导出</h3>
            </div>
          </header>
          <div class="help-rich">
            <p>「规则」页顶部提供「导出」「导入」按钮。导出会把分组、规则以及规则下的缓存与副本打包成单个 <code class="mono">redirect.pack</code> 文件（JSON），导入时选择该文件即可，后端自动解包，无需其它操作。</p>
            <ul class="help-points">
              <li><strong>导出选择</strong>：弹窗按分组树展示，默认全选全部分组及其规则；可单独取消某个分组或规则。缓存与副本随规则一并导出，不需要单独勾选。</li>
              <li><strong>导入合并</strong>：分组按标识（slug）复用，规则按 ID 或「分组 + 路径 + 方法」匹配后更新，缓存与副本覆盖写入；重复导入同一个文件不会产生重复数据。</li>
              <li><strong>内置规则</strong>：已存在的内置规则在导入时保持内置标记；新导入的同名规则不会变成内置，可正常删除。</li>
              <li><strong>命令行</strong>：<code class="mono">POST /admin/api/export</code> 接收 <code class="mono">{"group_ids":[…],"rule_ids":[…]}</code>（字段省略即全选）；<code class="mono">POST /admin/api/import</code> 直接以文件内容作为请求体。</li>
            </ul>
            <div class="help-callout soft">
              <icon name="database" :size="16"/>
              <span>导入会保留缓存的创建时间、过期时间与命中次数；已过期的缓存会被跳过，结果里会给出跳过的条目数。</span>
            </div>
          </div>
        </section>

        <section id="help-ws" class="card help-section">
          <header class="help-section-head">
            <div>
              <span class="eyebrow">对话组</span>
              <h3>WebSocket 回放</h3>
            </div>
          </header>
          <div class="help-rich">
            <ul class="help-points">
              <li><strong>一键标记</strong>：规则卡片上的 WebSocket 按钮会标记规则并自动切换透传；没有对话组时连接一次上游即可录制，之后按钮显示组数。</li>
              <li>握手复用 HTTP 规则的匹配路径，方法固定为 GET；本服务方法不是 GET 时保存会被校验拦截。</li>
              <li><strong>对话组</strong>：客户端每条消息按顺序匹配对话组（完全相同 / 包含 / 正则 / JSON 字段），命中后播放该组的帧。</li>
              <li><strong>帧</strong>：支持文本与二进制（Base64）；延迟是相对上一帧的间隔，第一帧的延迟从收到消息时开始计算。</li>
              <li><strong>开场主动推送</strong>：连接建立后立即发送，不需要客户端先发消息。</li>
              <li><strong>重复消息</strong>：同一条消息再次发送总是从第一帧重新播放，不保留上下文；可勾选「播完关闭连接」并设置关闭码。</li>
              <li><strong>透传录制</strong>：透传模式会实时转发上游，连接结束后用录制到的「客户端消息 → 服务端回复」覆盖对话组。</li>
              <li>编辑器中对话组、组内帧、开场帧都支持拖拽排序，箭头按钮保留为辅助操作。</li>
            </ul>
          </div>
        </section>

        <section id="help-cors" class="card help-section">
          <header class="help-section-head">
            <div>
              <span class="eyebrow">浏览器直连</span>
              <h3>跨域（CORS）</h3>
            </div>
          </header>
          <div class="help-rich">
            <p>代理入口默认开启宽松跨域：回显请求的 <code class="mono">Origin</code>，允许携带凭据，允许任意方法与请求头，预检请求直接返回 204，不再进入规则匹配。</p>
            <ul class="help-points">
              <li>响应会暴露 <code class="mono">X-Cache</code>、<code class="mono">X-Cache-Key</code>、<code class="mono">X-Cache-Variant</code>、<code class="mono">X-SSE-Cache</code>、<code class="mono">X-WS-Groups</code> 等排查用响应头。</li>
              <li>上游返回的 <code class="mono">Access-Control-*</code> 头会被丢弃，统一使用入口中间件生成的值，避免重复或冲突。</li>
              <li>浏览器的 Private Network Access 预检也会被放行（<code class="mono">Access-Control-Allow-Private-Network: true</code>）。</li>
              <li>如果浏览器仍报跨域，先确认请求的是代理地址 <code class="mono">/redirect/...</code> 而不是上游地址，并检查 HTTPS 页面请求 HTTP 地址导致的混合内容拦截。</li>
            </ul>
          </div>
        </section>

        <section id="help-faq" class="card help-section">
          <header class="help-section-head">
            <div>
              <span class="eyebrow">排查</span>
              <h3>常见问题</h3>
            </div>
          </header>
          <div class="help-faq">
            <article>
              <h4>日志出现「SSE 录制中断: context canceled」</h4>
              <p>这表示客户端在流结束前断开了连接，而本次请求又没有可写的缓存（规则关闭缓存，或缓存 Key 被判为 bypass），于是上游请求跟随客户端一起取消，录制随之中断。已收到的内容仍然正常返回给客户端。</p>
              <p><strong>处理</strong>：给规则开启缓存（可设 TTL 0 永久），这样客户端断开后服务端会继续读完上游并写入缓存；或者保持连接直到事件全部接收完。调试台切换页面、关闭标签页都会触发断开。</p>
            </article>
            <article>
              <h4>为什么 SSE 请求显示 BYPASS？</h4>
              <p>BYPASS 表示请求没有走缓存主流程，通常发生在无法读取请求体、规则加载失败、构建上游请求失败，或 SSE 录制被中断时。响应本身可能已经完整流出，需要结合日志里的原因列判断。</p>
            </article>
            <article>
              <h4>修改了缓存内容但没有生效</h4>
              <p>缓存页可能选中的是副本而不是源本。列表第一项（或标记「生效」的版本）才会被回放；修改其他版本后需要点「设为生效」。SSE 缓存还需确认修改的是当前生效版本。</p>
            </article>
            <article>
              <h4>内置样例无法删除</h4>
              <p>内置样例在接口与界面两层都限制删除，用于保证帮助文档中的地址始终可用。可以停用或修改参数；内置样例所在分组始终有规则，因此分组本身也无法删除。</p>
            </article>
            <article>
              <h4>调试台历史与刚才的响应不一致</h4>
              <p>历史记录保存在浏览器本地，包含请求模板、路径参数与响应快照。为控制体积，单条响应体最多保存前 48KB，超出时会显示「快照已截断」；超过上限的旧记录会被自动移除。需要完整响应时请重新发送请求。</p>
            </article>
            <article>
              <h4>上游返回 500，但客户端收到 200</h4>
              <p>说明规则启用了失败默认响应，且默认响应的状态码配置为 200。日志状态为 FALLBACK 并记录原因；若希望原样返回错误，请关闭失败默认响应。</p>
            </article>
            <article>
              <h4>请求没有命中任何规则</h4>
              <p>确认访问的是 <code class="mono">/redirect/{分组标识}{规则路径}</code>，方法与本服务方法一致，规则处于启用状态，且分组标识没有被修改。未命中时返回 404 与 <code class="mono">{"error":"no rule matched"}</code>。</p>
            </article>
            <article>
              <h4>通过反向代理访问后管理接口 404</h4>
              <p>管理资源与 API 使用相对于当前页面的 <code class="mono">admin/</code> 路径。请确认代理地址以 <code class="mono">/admin/</code> 结尾，并将其完整转发到后端 <code class="mono">/admin/</code>；例如 <code class="mono">/proxy/mock/admin/api/groups</code> 应转发到后端 <code class="mono">/admin/api/groups</code>。</p>
            </article>
          </div>
        </section>
      </div>
    </div>
  </div>`,
};
