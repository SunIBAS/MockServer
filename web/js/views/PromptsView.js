import { state, actions } from '../store.js';
import { t } from '../i18n.js';
import { copyText } from '../utils.js';

const { ref, reactive, computed, watch, onMounted } = window.Vue;

function splitList(text) {
  return String(text || '')
    .split(/[\s,，、;；]+/)
    .map(s => s.trim())
    .filter(Boolean);
}

function slugify(text) {
  return String(text || '')
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 40)
    .replace(/-+$/g, '');
}

const TEMPLATES = [
  {
    id: 'auto',
    icon: 'wand',
    title: '自动识别项目并补全接口',
    desc: '只需填写分组名称：AI 扫描当前项目，对比已有规则，自动创建缺失的接口并逐一测试。',
    fields: [
      {
        key: 'projectHint',
        label: '项目范围提示（可选）',
        type: 'textarea',
        rows: 2,
        wide: true,
        placeholder: '例如：只关注 src/pages 下的后台页面；忽略登录页；接口前缀统一用 /api',
        default: '',
        hint: '留空则由 AI 自行扫描当前项目中的页面、路由与请求调用；只填分组名称即可生成提示词。',
      },
    ],
    build(v, ctx) {
      const name = (ctx && ctx.name) || '';
      const hint = String(v.projectHint || '').trim();
      return [
        t('我需要你根据当前项目的实际代码，为分组「{name}」自动识别、补建并测试所需的 Mock 接口。我只会告诉你分组名称，其余由你分析决定。', { name }),
        t('- 第一步：扫描当前项目（页面、路由、组件、API 请求封装等），整理出前端需要的接口清单：方法、路径、Query 参数、请求体字段、期望响应结构，并区分哪些适合用本服务 mock。') + (hint ? t(' 范围提示：{hint}', { hint }) : ''),
        t('- 第二步：调用 GET /admin/api/groups 与 GET /admin/api/rules（必要时 GET /admin/api/datasets）检查该分组下已经存在的规则与数据集，和接口清单逐项比对；已存在且行为满足的直接复用，不要重复创建或删除已有规则。'),
        t('- 第三步：只为缺失或不满足的接口调用 POST /admin/api/ai/apply 创建/更新（保持幂等）。优先使用 mode=mock 模板或无状态条件场景；需要分页、筛选、增删改查的用 datasets + auto_crud（按文档 3.7/3.8 配置 field_rules、unique_constraints、patch_fields、conventions、derived_fields、preset、patch_all 与 conditional_scenarios）；不确定时先用 POST /admin/api/ai/preview 或 dry_run 预览。'),
        t('- 第四步：创建后对每个接口发送真实请求验证（正常路径 + 关键异常/参数分支），确认状态码与关键字段符合预期；失败则修正后重新测试。'),
        t('- 边界：只使用文档支持的能力，不要实现真实登录会话/权限、跨表事务、JOIN/SQL 聚合或复杂业务状态机；项目信息不足时先列出假设再创建；不要改动无关分组、内置规则，不要清空全部缓存或日志。'),
        t('- 最后汇总：接口清单表格（方法、入口 /redirect/{slug}/...、状态：已存在 / 新建 / 更新、验证结果），并给出每条接口的 curl 示例。'),
      ].join('\n');
    },
  },
  {
    id: 'crud',
    icon: 'database',
    title: '有状态 CRUD（列表 / 详情 / 新增 / 修改 / 删除）',
    desc: '一个数据集 + auto_crud，自动生成 5 个接口，适合后台列表页联调。',
    fields: [
      { key: 'resourceLabel', label: '业务对象', placeholder: '用户', default: '用户' },
      { key: 'dataset', label: '数据集名称', placeholder: 'users', default: 'users', hint: '英文小写，用于 datasets[].name' },
      { key: 'basePath', label: '接口前缀', placeholder: '/api/users', default: '/api/users' },
      {
        key: 'envelope',
        label: '响应信封',
        type: 'select',
        default: 'data',
        options: [
          { value: 'data', label: 'data（默认 {data, meta}）' },
          { value: 'code', label: 'code（{code:0, data}）' },
          { value: 'raw', label: 'raw（直接返回数组/对象）' },
        ],
      },
      {
        key: 'fields',
        label: '记录字段（逗号或换行分隔）',
        type: 'textarea',
        rows: 2,
        wide: true,
        default: 'name, email, phone, role, status, createdAt',
        hint: 'AI 会据此生成种子数据与字段校验，可按页面实际字段修改。',
      },
    ],
    build(v) {
      const fields = splitList(v.fields);
      const emailField = fields.find(f => /mail/i.test(f)) || '';
      const statusField = fields.find(f => /status|state/i.test(f)) || '';
      const lines = [
        t('我要联调「{label}」管理页面，需要一组有状态 CRUD 模拟接口。', { label: v.resourceLabel || t('业务对象') }),
        t('- 使用数据集 {dataset}（主键 id），接口前缀 {basePath}；通过 ai/apply 的 datasets + auto_crud 一次生成 5 个接口（列表 / 详情 / 新增 / 更新 / 删除），envelope={envelope}。', {
          dataset: v.dataset || 'users', basePath: v.basePath || '/api/users', envelope: v.envelope || 'data',
        }),
        t('- 记录字段：{fields}。', { fields: fields.join(t('、')) || t('按常见业务字段补充') }),
        t('- 列表支持 page / pageSize 分页、关键字搜索和常用字段精确过滤；seed_template 准备 15 条左右种子数据（可用 @cname、@email、@iso_now 等占位符）。'),
      ];
      const rules = [];
      if (emailField) rules.push(t('{field} 配置 field_rules.email 校验并设为唯一', { field: emailField }));
      if (statusField) rules.push(t('{field} 配置 field_rules.enum', { field: statusField }));
      if (rules.length) lines.push(t('- 将名称类字段加入 required_fields；{rules}。', { rules: rules.join(t('，')) }));
      else lines.push(t('- 配置合理的 required_fields 与 field_rules。'));
      lines.push(t('- 仅允许通过 PATCH 修改必要业务字段（patch_fields，不含主键）；删除动作按项目约定返回 200 或 204。'));
      lines.push(t('- 创建后实际请求列表、创建、修改、删除各一次，确认数据写入 SQLite 且刷新后仍在，并给出 curl。'));
      return lines.join('\n');
    },
  },
  {
    id: 'dashboard',
    icon: 'zap',
    title: '仪表盘 / 统计接口',
    desc: '静态模板 + 条件场景：未登录 401、缺参默认 30 天、非法参数 400。',
    fields: [
      { key: 'endpoint', label: '接口路径', placeholder: '/api/dashboard/summary', default: '/api/dashboard/summary' },
      { key: 'rangeParam', label: '时间范围参数名', default: 'range' },
      { key: 'authHeader', label: '登录请求头名', default: 'Authorization' },
      {
        key: 'metrics',
        label: '指标（逗号或换行分隔）',
        type: 'textarea',
        rows: 2,
        wide: true,
        default: 'totalUsers（总用户数）、todayOrders（今日订单数）、todaySales（今日销售额）、conversionRate（转化率）',
      },
    ],
    build(v) {
      const metrics = String(v.metrics || '').split(/[\n,，、;；]+/).map(s => s.trim()).filter(Boolean);
      const range = String(v.rangeParam || '').trim() || 'range';
      const auth = String(v.authHeader || '').trim() || 'Authorization';
      return [
        t('我要联调一个仪表盘概览接口 GET {endpoint}，无需真实上游，使用 mode=mock 静态模板并 persist=true 固定一次生成的结果。', { endpoint: v.endpoint || '/api/dashboard/summary' }),
        t('- 默认响应返回 data，包含指标：{metrics}，并带更新时间与近 {range} 天的趋势或日期字段（可用 @iso_now / @date_ago / @date_range）。', {
          metrics: metrics.join(t('、')) || t('常用统计指标'), range,
        }),
        t('- 配置 conditional_scenarios + 命名 scenarios（不要手工设置 active_scenario）：'),
        t('  1) 请求头 {auth} 缺失 → 401 场景（如 {"error":{"code":"UNAUTHORIZED","message":"未登录"}}）；', { auth }),
        t('  2) Query 参数 {range} 缺失 → 默认 30 天的命名场景（返回 range=30 口径的数据）；', { range }),
        t('  3) Query 参数 {range} 非法（invalid，format=int） → 400 场景（提示时间范围必须是整数）；', { range }),
        t('  4) Query 参数 {range} 为合法整数 → 走默认响应（可用 ${int:{range}|30} 按传入天数返回）。', { range }),
        t('- 非法参数按「不是整数」判断即可；这是无状态模拟，不需要真实登录会话、权限系统或聚合引擎，数字用模板随机或静态值即可。'),
        t('- 创建后分别用无 Authorization、带 Authorization 但缺 {range}、{range}=abc、{range}=7 各请求一次，验证 401/200(30天)/400/200，并给出 curl。', { range }),
      ].join('\n');
    },
  },
  {
    id: 'auth',
    icon: 'shield',
    title: '登录 / 鉴权与异常场景',
    desc: '固定 Token 登录 + 受保护接口按 Authorization 头自动返回 401/200。',
    fields: [
      { key: 'loginPath', label: '登录接口路径', default: '/api/login' },
      { key: 'protectedPath', label: '受保护接口路径', default: '/api/profile' },
      { key: 'token', label: '固定演示 Token', default: 'demo-token-123' },
    ],
    build(v) {
      const token = String(v.token || '').trim() || 'demo-token-123';
      return [
        t('我要模拟一个最简登录 + 受保护接口，不需要真实账号体系：'),
        t('- POST {path}：使用 mode=mock 静态模板，返回 {"token":"{token}","user":{"id":1,"name":"@cname","role":"admin"}}；明确这是固定演示 token。', {
          path: v.loginPath || '/api/login', token,
        }),
        t('- GET {path}：默认响应 200 返回用户资料；配置 conditional_scenarios：请求头 Authorization 缺失（missing）→ 401 命名场景 unauth（{"error":{"code":"UNAUTHORIZED","message":"未登录"}}）；带 Authorization 时走默认 200。', {
          path: v.protectedPath || '/api/profile',
        }),
        t('- 可按需再加一个命名场景 forbidden（403），但不要手工切换 active_scenario，保持按请求自动判断。'),
        t('- 明确边界：不要实现真实注册/登出、会话状态、token 校验或吊销，也不要用跨表事务；这是无状态 mock。'),
        t('- 创建后分别带与不带 Authorization 请求 GET {path} 验证 200 与 401，并给出 curl。', {
          path: v.protectedPath || '/api/profile',
        }),
      ].join('\n');
    },
  },
  {
    id: 'list',
    icon: 'layers',
    title: '分页 / 筛选 / 搜索列表',
    desc: '数据集分页吸附、越界夹取、过滤与搜索字段、组合唯一约束。',
    fields: [
      { key: 'dataset', label: '数据集名称', default: 'orders' },
      { key: 'basePath', label: '接口前缀', default: '/api/orders' },
      { key: 'filterFields', label: '过滤字段（逗号分隔）', default: 'status, client' },
      { key: 'searchFields', label: '搜索字段（逗号分隔）', default: 'orderNo, client' },
      { key: 'pageSizeOptions', label: '分页档位', default: '5, 10, 20, 50', hint: 'pageSize 会就近吸附到这些档位。' },
    ],
    build(v) {
      const filters = splitList(v.filterFields);
      const search = splitList(v.searchFields);
      const opts = splitList(v.pageSizeOptions).map(Number).filter(n => Number.isFinite(n) && n > 0);
      const optsText = (opts.length ? opts : [5, 10, 20, 50]).join(', ');
      const firstFilter = filters[0] || 'status';
      return [
        t('我要联调一个带分页、过滤、搜索的列表页，使用有状态数据集（数据来自 SQLite，不是每次随机模板）：'),
        t('- 数据集 {dataset}，接口前缀 {basePath}，通过 datasets + auto_crud 生成 CRUD 接口，seed_template 预置约 30 条种子数据。', {
          dataset: v.dataset || 'orders', basePath: v.basePath || '/api/orders',
        }),
        t('- conventions：page_size_options=[{opts}]、snap_page_size=true（pageSize 就近吸附）、clamp_page=true（页码越界夹到最后一页）、error_code_style="lower"。', { opts: optsText }),
        t('- 列表过滤字段：{filters}；搜索字段 search_fields：{search}；排序支持 ?sort=-createdAt 等。', {
          filters: filters.join(t('、')) || t('按需求补充'), search: search.join(t('、')) || t('按需求补充'),
        }),
        t('- 示例查询：?page=1&pageSize=20&{filter}=...&search=...；响应信封默认 data（{data, meta}）。', { filter: firstFilter }),
        t('- 按字段配置 required_fields、field_rules（enum/pattern/email 等）和 unique_constraints 组合唯一约束；冲突按约定返回 409 或 422 并在结果里说明。'),
        t('- 创建后用 curl 验证：分页吸附、越界页码夹取、过滤、搜索各一次，并展示 meta 与 X-Total-Count。'),
      ].join('\n');
    },
  },
  {
    id: 'status-actions',
    icon: 'hash',
    title: '状态派生字段与固定动作',
    desc: 'status=paid 自动写入时间戳；无请求体 POST 用 preset patch 表示已读/支付/取消。',
    fields: [
      { key: 'dataset', label: '数据集名称', default: 'orders' },
      { key: 'basePath', label: '接口前缀', default: '/api/orders' },
      { key: 'statusField', label: '状态字段', default: 'status' },
      { key: 'paidStatus', label: '已支付状态值', default: 'paid' },
      { key: 'timestampField', label: '时间戳字段', default: 'paidAt' },
      { key: 'actionPath', label: '已读动作路径（含 ${id}）', default: '/${id}/read' },
    ],
    build(v) {
      const st = String(v.statusField || '').trim() || 'status';
      const paid = String(v.paidStatus || '').trim() || 'paid';
      const ts = String(v.timestampField || '').trim() || 'paidAt';
      const base = String(v.basePath || '').trim() || '/api/orders';
      const actionPath = String(v.actionPath || '').trim() || '/${id}/read';
      const idVar = '${id}';
      return [
        t('我要模拟带固定动作与状态派生字段的订单/工单数据，使用有状态数据集：'),
        t('- 数据集 {dataset}，接口前缀 {base}，通过 datasets + auto_crud 生成基础 CRUD；seed_template 预置若干不同状态的种子数据。', {
          dataset: v.dataset || 'orders', base,
        }),
        t('- derived_fields：当 {st} = "{paid}" 时写入 {ts} = "@iso_now" 并清理 cancelledAt；否则（else）清理 {ts}；取消状态 {st}="cancelled" 时写入 cancelledAt="@iso_now" 并清理 {ts}。', { st, paid, ts }),
        t('- patch_fields 白名单包含 {st}、{ts}、read、cancelledAt 等允许修改的字段（不含主键）。', { st, ts }),
        t('- 固定动作（无请求体的 POST，规则直接用 dataset op=patch + preset，不要另写模板；注意规则里的路径变量写作 ${id}）：'),
        t('  · POST {base}{actionPath} → preset {"read": true}，返回 200 更新后的记录；', { base, actionPath }),
        t('  · POST {base}/{id}/pay → preset {"{st}": "{paid}"}，由 derived_fields 自动写入 {ts}；', { base, id: idVar, st, paid, ts }),
        t('  · POST {base}/{id}/cancel → preset {"{st}": "cancelled"}，由 derived_fields 写入 cancelledAt 并清理 {ts}。', { base, id: idVar, st, ts }),
        t('- 创建后实际调用一次已读动作、一次支付、一次取消，确认派生字段写入/清空生效并给出 curl。'),
      ].join('\n');
    },
  },
  {
    id: 'batch',
    icon: 'checkCircle',
    title: '批量操作 / 全部已读',
    desc: 'patch_all 按 Query 过滤批量更新，配合 204 规则返回空响应体。',
    fields: [
      { key: 'dataset', label: '数据集名称', default: 'notices' },
      { key: 'basePath', label: '接口前缀', default: '/api/notices' },
      { key: 'filterField', label: '过滤字段', default: 'userId' },
      { key: 'preset', label: '批量更新内容（JSON）', default: '{"read": true}' },
      { key: 'singleAction', label: '单条已读动作路径（含 ${id}）', default: '/${id}/read' },
    ],
    build(v) {
      const base = String(v.basePath || '').trim() || '/api/notices';
      const preset = String(v.preset || '').trim() || '{"read": true}';
      const filter = String(v.filterField || '').trim() || 'userId';
      const idVar = '${id}';
      const singleAction = String(v.singleAction || '').trim() || '/${id}/read';
      return [
        t('我要模拟带「全部已读」批量操作的通知/列表数据，使用有状态数据集：'),
        t('- 数据集 {dataset}，接口前缀 {base}，通过 datasets + auto_crud 生成基础 CRUD；seed_template 预置多条 read=false 的记录。', {
          dataset: v.dataset || 'notices', base,
        }),
        t('- patch_fields 包含 read（以及允许修改的业务字段），列表支持按 {filter}、read 等字段过滤。', { filter }),
        t('- 批量接口：POST {base}/read-all?{filter}=xxx，规则绑定 mock_response.dataset = {name:"{dataset}", op:"patch_all", preset: {preset}}，规则 status 设为 204（空响应体）。', {
          base, filter, dataset: v.dataset || 'notices', preset,
        }),
        t('- 单条已读接口：POST {base}{singleAction}，规则 op=patch + preset {preset}，返回 200 更新后的记录。', { base, singleAction, preset }),
        t('- patch_all 只做轻量批量更新：按 Query 精确过滤后批量改字段，不做跨表事务和复杂业务规则；如果请求未带 {filter} 会更新全部记录，请谨慎并在说明里提示。', { filter }),
        t('- 创建后实际调用一次批量接口并查询列表，确认只有匹配 {filter} 的记录被更新，给出 curl。', { filter }),
      ].join('\n');
    },
  },
];

export default {
  name: 'PromptsView',
  setup() {
    const activeId = ref('auto');
    const groupName = ref('');
    const groupSlug = ref('');
    const slugTouched = ref(false);
    const nameTouched = ref(false);
    const extra = ref('');
    const outputEl = ref(null);

    const values = reactive({});
    for (const tpl of TEMPLATES) {
      values[tpl.id] = {};
      for (const f of tpl.fields) values[tpl.id][f.key] = f.default ? t(f.default) : '';
    }

    function aiDocURL() {
      return new URL('ai.md', location.href).href;
    }
    function aiSchemaURL() {
      return new URL('api/ai/schema', location.href).href;
    }
    function openDoc() {
      window.open(aiDocURL(), '_blank', 'noopener');
    }

    const activeTemplate = computed(() => TEMPLATES.find(t => t.id === activeId.value) || TEMPLATES[0]);

    watch(groupName, (val) => {
      if (!slugTouched.value) groupSlug.value = slugify(val);
    });

    const nameError = computed(() => (!groupName.value.trim() ? t('请填写分组名称（必填）') : ''));
    const showNameError = computed(() => !!nameError.value && nameTouched.value);
    const slugError = computed(() => {
      const s = groupSlug.value.trim();
      if (!s) return '';
      if (!/^[a-z0-9][a-z0-9-]{0,39}$/.test(s)) {
        return t('分组标识需以小写字母或数字开头，只包含小写字母、数字、中划线，最多 40 位');
      }
      return '';
    });
    const promptValid = computed(() => !nameError.value && !slugError.value);

    const existingGroup = computed(() => {
      const name = groupName.value.trim().toLowerCase();
      const slug = (groupSlug.value.trim() || slugify(groupName.value)).toLowerCase();
      if (!name && !slug) return null;
      return (state.groups || []).find(g => {
        const gs = String(g.slug || '').toLowerCase();
        const gn = String(g.name || '').trim().toLowerCase();
        return (!!slug && gs === slug) || (!!name && gn === name);
      }) || null;
    });

    const promptText = computed(() => {
      if (!promptValid.value) return '';
      const tpl = activeTemplate.value;
      const v = values[tpl.id] || {};
      const name = groupName.value.trim();
      const slug = (groupSlug.value.trim() || slugify(groupName.value)).toLowerCase();
      const lines = [];
      lines.push(t('请先阅读 {doc} 与 {schema}，按文档操作这个 Mock Server（服务地址：{origin}）。', {
        doc: aiDocURL(), schema: aiSchemaURL(), origin: location.origin,
      }));
      lines.push('');
      lines.push(t('【分组】'));
      if (existingGroup.value) {
        lines.push(t('分组「{name}」已存在，slug 为 {slug}。请复用该分组，不要新建重复分组，也不要删除分组里的其它规则；只创建或更新本次需求涉及的规则。', {
          name: existingGroup.value.name, slug: existingGroup.value.slug,
        }));
      } else {
        lines.push(t('分组名称：{name}', { name }));
        lines.push(t('分组标识 slug：{slug}', {
          slug: slug || t('请根据分组名称生成一个小写字母/数字/中划线 slug（不超过 40 位）'),
        }));
      }
      lines.push('');
      lines.push(t('【目标与需求】'));
      lines.push(tpl.build(v, { slug, name }));
      const extraText = extra.value.trim();
      if (extraText) {
        lines.push('');
        lines.push(t('【补充要求】'));
        lines.push(extraText);
      }
      lines.push('');
      lines.push(t('【执行要求】'));
      lines.push(t('1. 使用 POST /admin/api/ai/apply 声明式创建或更新（必要时先 POST /admin/api/ai/preview 预览），保持幂等，不要改动无关分组和规则。'));
      lines.push(t('2. 模拟接口使用无后端模式（mode=mock 或 datasets），创建后实际请求验证：给出每个接口的入口路径、示例 curl、状态码和关键响应片段。'));
      lines.push(t('3. 不要删除内置规则，不要清空全部缓存或日志；不确定时先用 dry_run 预览并向我确认。'));
      lines.push(t('4. 只使用服务已支持的轻量能力（模板、SQLite CRUD 数据集、无状态条件场景、@date_ago/@date_range）；不要实现真实登录会话/权限、跨表事务、JOIN/SQL 聚合或复杂业务状态机，超出范围请直接说明。'));
      lines.push(t('5. 完成后汇总：分组标识、各接口入口（/redirect/{slug}...）、数据集与关键配置说明。'));
      return lines.join('\n');
    });

    function selectAll() {
      const el = outputEl.value;
      if (!el) return;
      el.focus();
      el.select();
      try { el.setSelectionRange(0, el.value.length); } catch { /* ignore */ }
    }

    async function copyPrompt() {
      nameTouched.value = true;
      if (!promptValid.value) {
        actions.notify(nameError.value || slugError.value || t('请先补全必填项'), 'error');
        return;
      }
      const ok = await copyText(promptText.value);
      if (ok) {
        actions.notify(t('AI 提示词已复制'), 'success', 1800);
        return;
      }
      selectAll();
      actions.notify(t('复制失败，已选中全文，请按 Ctrl+C 手动复制'), 'error', 5200);
    }

    onMounted(() => {
      actions.loadGroups({ silent: true });
    });

    return {
      templates: TEMPLATES,
      activeId,
      activeTemplate,
      values,
      groupName,
      groupSlug,
      slugTouched,
      nameTouched,
      extra,
      outputEl,
      nameError,
      showNameError,
      slugError,
      promptValid,
      existingGroup,
      promptText,
      openDoc,
      selectAll,
      copyPrompt,
    };
  },
  template: `
  <div class="view">
    <header class="view-head">
      <div>
        <span class="eyebrow">{{ $t('场景模板 · 复制给 AI') }}</span>
        <h2>{{ $t('AI 提示词') }}</h2>
        <p>{{ $t('选择场景模板并填写分组与需求，实时生成完整提示词；复制给 AI 工具即可通过') }} <code class="mono">POST /admin/api/ai/apply</code> {{ $t('创建或更新模拟接口。') }}</p>
      </div>
      <div class="view-actions">
        <button class="btn btn-sm" @click="openDoc"><icon name="external" :size="14"/>{{ $t('打开 ai.md') }}</button>
      </div>
    </header>

    <div class="prompts-layout">
      <section class="card">
        <div class="card-head">
          <div>
            <h3>{{ $t('1. 选择场景') }}</h3>
            <p>{{ $t('每个模板都会生成一份带分组约束、接口需求与验证步骤的提示词，表单内容都可以修改。') }}</p>
          </div>
        </div>
        <div class="prompt-templates">
          <button v-for="tpl in templates" :key="tpl.id" type="button" class="template-card"
            :class="{ active: activeId === tpl.id }" @click="activeId = tpl.id">
            <span class="template-icon"><icon :name="tpl.icon" :size="15"/></span>
            <span class="template-copy">
              <strong>{{ $t(tpl.title) }}</strong>
              <small>{{ $t(tpl.desc) }}</small>
            </span>
            <span v-if="activeId === tpl.id" class="template-check"><icon name="check" :size="14"/></span>
          </button>
        </div>

        <div class="prompt-form">
          <div class="settings-grid">
            <label class="field-block">
              <span class="field-label">{{ $t('分组名称 *') }}</span>
              <input class="input" :class="{ invalid: showNameError }" v-model="groupName"
                :placeholder="$t('例如：商城后台 / cms')" @blur="nameTouched = true" />
              <span v-if="showNameError" class="field-hint error">{{ nameError }}</span>
              <span v-else class="field-hint">{{ $t('必填；用于提示词中指定 AI 使用的分组。') }}</span>
            </label>
            <label class="field-block">
              <span class="field-label">{{ $t('分组标识 slug') }}</span>
              <input class="input mono" :class="{ invalid: !!slugError }" v-model="groupSlug"
                :placeholder="$t('自动由名称生成，如 shop')" @input="slugTouched = true" />
              <span v-if="slugError" class="field-hint error">{{ slugError }}</span>
              <span v-else class="field-hint">{{ $t('小写字母、数字、中划线，≤ 40 位；留空则由 AI 根据名称生成。') }}</span>
            </label>
          </div>

          <div v-if="existingGroup" class="alert alert-warning">
            <icon name="alert" :size="16"/>
            <span>{{ $t('分组已存在（名称「{name}」，标识', { name: $name(existingGroup.name) }) }} <code class="mono">{{ existingGroup.slug }}</code>{{ $t('）。仍可生成并复制提示词，提示词会要求 AI 复用该分组并更新同名规则，不会阻塞。') }}</span>
          </div>

          <div>
            <div class="field-label" style="margin-bottom:8px">{{ $t('2. 填写「{name}」参数', { name: $t(activeTemplate.title) }) }}</div>
            <div class="settings-grid">
              <label v-for="f in activeTemplate.fields" :key="f.key" class="field-block" :class="{ wide: f.wide }">
                <span class="field-label">{{ $t(f.label) }}</span>
                <textarea v-if="f.type === 'textarea'" class="input" :rows="f.rows || 2"
                  v-model="values[activeTemplate.id][f.key]" :placeholder="f.placeholder ? $t(f.placeholder) : ''"></textarea>
                <select v-else-if="f.type === 'select'" class="input" v-model="values[activeTemplate.id][f.key]">
                  <option v-for="o in f.options" :key="o.value" :value="o.value">{{ $t(o.label) }}</option>
                </select>
                <input v-else class="input" type="text" v-model="values[activeTemplate.id][f.key]" :placeholder="f.placeholder ? $t(f.placeholder) : ''" />
                <span v-if="f.hint" class="field-hint">{{ $t(f.hint) }}</span>
              </label>
            </div>
          </div>

          <label class="field-block">
            <span class="field-label">{{ $t('3. 补充要求（可选）') }}</span>
            <textarea class="input" rows="2" v-model="extra"
              :placeholder="$t('例如：只需要 GET 列表和 PATCH 状态；字段名用下划线风格；返回统一 { code, data, message }……')"></textarea>
          </label>
        </div>
      </section>

      <aside class="card prompt-output-card">
        <div class="card-head">
          <div>
            <h3>{{ $t('生成的完整提示词') }}</h3>
            <p>{{ $t('随表单实时更新；可在下方文本框内手动选择任意片段复制。') }}</p>
          </div>
          <div class="view-actions">
            <button class="btn btn-sm btn-ghost" @click="selectAll" :disabled="!promptValid"><icon name="edit" :size="14"/>{{ $t('全选文本') }}</button>
            <button class="btn btn-sm btn-primary" @click="copyPrompt" :disabled="!promptValid"
              :title="promptValid ? $t('复制完整提示词') : $t('请先填写分组名称')"><icon name="copy" :size="14"/>{{ $t('复制提示词') }}</button>
          </div>
        </div>

        <div v-if="!groupName.trim()" class="alert alert-warning">
          <icon name="info" :size="16"/>
          <span>{{ $t('请先填写分组名称：每个提示词都要求指定分组，填写后会自动生成完整内容。') }}</span>
        </div>
        <div v-else-if="slugError" class="alert alert-error">
          <icon name="alert" :size="16"/>
          <span>{{ slugError }}</span>
        </div>

        <textarea ref="outputEl" class="input prompt-output mono" readonly :value="promptText"
          spellcheck="false" :placeholder="$t('填写分组名称后自动生成完整提示词')"></textarea>

        <div class="field-hint prompt-foot">
          <icon name="info" :size="13"/>
          <span>{{ $t('复制按钮失败时会自动选中全文，可手动按 Ctrl+C；也可以直接用鼠标在文本框中拖选所需内容。') }}</span>
        </div>

        <div class="help-callout soft prompt-boundary">
          <icon name="shield" :size="15"/>
          <span>{{ $t('能力边界：服务支持模板、SQLite CRUD 数据集、无状态条件场景与轻量日期占位符；不实现真实登录会话/权限、跨表事务、JOIN/SQL 聚合或复杂业务状态机。') }}</span>
        </div>
      </aside>
    </div>
  </div>`,
};
