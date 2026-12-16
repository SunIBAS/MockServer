import { state, actions } from '../store.js';
import { api } from '../api.js';
import { fmtRelative, fmtNumber, copyText, resolveRuleDataset } from '../utils.js';

const { computed, ref, reactive, onMounted } = window.Vue;

const OP_LABELS = {
  list: '列表',
  get: '详情',
  create: '创建',
  update: '更新',
  patch: '局部更新',
  delete: '删除',
  batch_delete: '批量删除',
  patch_all: '批量更新',
};

function pretty(v) {
  if (v === undefined || v === null || v === '') return '';
  if (typeof v === 'string') {
    try { return JSON.stringify(JSON.parse(v), null, 2); } catch { return v; }
  }
  try { return JSON.stringify(v, null, 2); } catch { return String(v); }
}

export default {
  name: 'DatasetsView',
  setup() {
    const datasets = ref([]);
    const loading = ref(false);
    const error = ref('');
    const expanded = reactive({});
    const details = reactive({});
    const detailLoading = reactive({});
    const detailError = reactive({});
    const busy = reactive({});

    async function load({ silent = false } = {}) {
      if (!silent) loading.value = true;
      try {
        const list = await api.datasets();
        datasets.value = Array.isArray(list) ? list : [];
        error.value = '';
      } catch (e) {
        error.value = e.message;
        if (!silent) actions.notify('加载数据集失败：' + e.message, 'error');
      } finally {
        loading.value = false;
      }
    }

    async function loadDetail(id, { silent = false } = {}) {
      if (!silent) detailLoading[id] = true;
      try {
        const data = await api.datasetDetail(id, 50);
        details[id] = data;
        detailError[id] = '';
      } catch (e) {
        detailError[id] = e.message;
      } finally {
        detailLoading[id] = false;
      }
    }

    async function toggle(ds) {
      if (expanded[ds.id]) {
        expanded[ds.id] = false;
        return;
      }
      expanded[ds.id] = true;
      if (!details[ds.id]) await loadDetail(ds.id);
    }

    async function resetDataset(ds) {
      const ok = await actions.askConfirm(
        `按种子模板重置数据集「${ds.name}」？当前 ${ds.record_count} 条记录会被替换为初始数据。`,
        { title: '重置数据集', okText: '重置', danger: true },
      );
      if (!ok) return;
      busy[ds.id] = 'reset';
      try {
        await api.resetDataset(ds.id, {});
        actions.notify(`数据集「${ds.name}」已重置`);
        expanded[ds.id] = true;
        await Promise.all([load({ silent: true }), loadDetail(ds.id, { silent: true })]);
      } catch (e) {
        actions.notify('重置失败：' + e.message, 'error', 4600);
      } finally {
        busy[ds.id] = '';
      }
    }

    async function removeDataset(ds) {
      const bound = boundRules(ds);
      const tail = bound.length
        ? `当前仍有 ${bound.length} 条规则绑定它（${bound.slice(0, 4).map(r => r.name).join('、')}${bound.length > 4 ? ' 等' : ''}），删除后这些规则请求时会返回 DATASET_NOT_FOUND，且数据集不会自动恢复。`
        : '删除后不可撤销。';
      const ok = await actions.askConfirm(
        `删除数据集「${ds.name}」及其全部 ${ds.record_count} 条记录？${tail}`,
        { title: '删除数据集', okText: bound.length ? '仍要删除' : '删除', danger: true },
      );
      if (!ok) return;
      busy[ds.id] = 'delete';
      try {
        await api.deleteDataset(ds.id, bound.length > 0);
        actions.notify(`数据集「${ds.name}」已删除${bound.length ? '，相关规则需重建数据集或解绑' : ''}`, bound.length ? 'warning' : 'success', 3600);
        delete expanded[ds.id];
        delete details[ds.id];
        await load({ silent: true });
      } catch (e) {
        actions.notify('删除失败：' + e.message, 'error', 4600);
      } finally {
        busy[ds.id] = '';
      }
    }

    function boundRules(ds) {
      return (state.rules || []).filter(r => {
        const resolved = resolveRuleDataset(r, datasets.value);
        return !!resolved && resolved.id === ds.id;
      });
    }

    function ruleOp(r) {
      const op = (r.mock_response && r.mock_response.dataset && r.mock_response.dataset.op) || '';
      return OP_LABELS[op] || op || '—';
    }

    function ruleOpText(r) {
      const label = ruleOp(r);
      if (!label || label === '—') return '';
      return String(r.name || '').includes(label) ? '' : label;
    }

    function seedText(v) {
      return pretty(v) || '[]';
    }

    function recordText(rec) {
      return pretty(rec);
    }

    function recordsText(id) {
      const d = details[id];
      if (!d) return '';
      const text = (d.records || []).map(recordText).join('\n\n');
      return text || '（暂无记录）';
    }

    function advancedConfig(ds) {
      const cfg = {};
      if (ds.field_rules && Object.keys(ds.field_rules).length) cfg.field_rules = ds.field_rules;
      if (ds.unique_constraints && ds.unique_constraints.length) cfg.unique_constraints = ds.unique_constraints;
      if (ds.patch_fields && ds.patch_fields.length) cfg.patch_fields = ds.patch_fields;
      if (ds.conventions && Object.keys(ds.conventions).length) cfg.conventions = ds.conventions;
      if (ds.derived_fields && ds.derived_fields.length) cfg.derived_fields = ds.derived_fields;
      return cfg;
    }

    function hasAdvanced(ds) {
      return Object.keys(advancedConfig(ds)).length > 0;
    }

    function advancedText(ds) {
      return pretty(advancedConfig(ds));
    }

    function metaChips(ds) {
      const chips = [];
      if (ds.unique_fields && ds.unique_fields.length) chips.push({ label: '唯一', value: ds.unique_fields.join(', ') });
      if (ds.required_fields && ds.required_fields.length) chips.push({ label: '必填', value: ds.required_fields.join(', ') });
      if (ds.search_fields && ds.search_fields.length) chips.push({ label: '搜索', value: ds.search_fields.join(', ') });
      if (ds.field_rules && Object.keys(ds.field_rules).length) chips.push({ label: '字段规则', value: Object.keys(ds.field_rules).join(', ') });
      if (ds.unique_constraints && ds.unique_constraints.length) chips.push({ label: '组合唯一', value: ds.unique_constraints.map(c => c.join('+')).join(', ') });
      if (ds.patch_fields && ds.patch_fields.length) chips.push({ label: 'PATCH 白名单', value: ds.patch_fields.join(', ') });
      return chips;
    }

    async function copyContent(text, label) {
      const ok = await copyText(text);
      if (ok) actions.notify(label + '已复制', 'success', 1800);
      else actions.notify('复制失败，请手动选择文本复制', 'error', 3600);
    }

    const stats = computed(() => {
      const list = datasets.value;
      const totalRecords = list.reduce((n, ds) => n + Number(ds.record_count || 0), 0);
      const ruleIds = new Set();
      let withRules = 0;
      for (const ds of list) {
        const rules = boundRules(ds);
        if (rules.length) withRules++;
        for (const r of rules) ruleIds.add(r.id);
      }
      return { count: list.length, totalRecords, boundRules: ruleIds.size, withRules };
    });

    onMounted(() => {
      load();
      if (!state.rulesLoaded) actions.loadRules({ silent: true });
    });

    return {
      state, actions, datasets, loading, error, expanded, details, detailLoading, detailError, busy,
      load, toggle, resetDataset, removeDataset, boundRules, ruleOp, ruleOpText, seedText, recordText, recordsText,
      hasAdvanced, advancedText, metaChips, copyContent, stats, fmtRelative, fmtNumber,
    };
  },
  template: `
  <div class="view scroll-view">
    <header class="view-head">
      <div>
        <span class="eyebrow"><icon name="database" :size="13"/>有状态模拟数据</span>
        <h2>数据集</h2>
        <p>AI 通过 <code class="mono">ai/apply</code> 声明的有状态 CRUD 数据集；规则通过 <code class="mono">mock_response.dataset</code> 绑定到这里的数据，支持分页、过滤、搜索、排序与增删改查。</p>
      </div>
      <div class="view-actions">
        <button class="btn" @click="load()"><icon name="refresh" :size="16" :class="{ spin: loading }"/>刷新</button>
      </div>
    </header>

    <div v-if="error" class="alert alert-error"><icon name="alert" :size="16"/><span>{{ error }}</span></div>

    <loading-block v-if="loading && !datasets.length" :rows="4"/>
    <div v-else-if="!datasets.length" class="card empty-card">
      <empty-state icon="database" title="还没有数据集"
        description="在 AI 对话中调用 POST /admin/api/ai/apply 声明 datasets（可配 auto_crud 自动生成 CRUD 规则）后，这里会显示数据集配置与记录。">
        <button class="btn" @click="load()"><icon name="refresh" :size="16"/>刷新</button>
      </empty-state>
    </div>

    <template v-else>
      <div class="dataset-stats">
        <div class="card mini-stat">
          <span>数据集</span>
          <strong>{{ fmtNumber(stats.count) }}</strong>
          <small>{{ stats.withRules }} 个已绑定规则</small>
        </div>
        <div class="card mini-stat">
          <span>记录总数</span>
          <strong>{{ fmtNumber(stats.totalRecords) }}</strong>
          <small>所有数据集当前记录合计</small>
        </div>
        <div class="card mini-stat">
          <span>绑定规则</span>
          <strong>{{ fmtNumber(stats.boundRules) }}</strong>
          <small>引用这些数据集的规则</small>
        </div>
      </div>

      <div class="dataset-list">
        <article v-for="ds in datasets" :key="ds.id" class="card dataset-card">
          <div class="dataset-card-head">
            <div class="dataset-avatar"><icon name="database" :size="19"/></div>
            <div class="dataset-title">
              <div class="rule-title-row">
                <h3>{{ ds.name }}</h3>
                <span class="group-chip" :title="'所属分组 ' + (ds.group_slug || '（未分组）')">
                  <icon name="layers" :size="12"/>
                  <code v-if="ds.group_slug" class="mono">{{ ds.group_slug }}</code>
                  <span v-else>未分组</span>
                </span>
                <span class="badge badge-green"><icon name="hash" :size="12"/>{{ fmtNumber(ds.record_count) }} 条记录</span>
                <span class="badge badge-muted"><icon name="key" :size="12"/>主键 {{ ds.id_field || 'id' }}</span>
                <span v-if="hasAdvanced(ds)" class="badge badge-info"><icon name="sliders" :size="12"/>高级配置</span>
              </div>
              <div class="dataset-sub">
                <span><icon name="clock" :size="12"/>更新于 {{ fmtRelative(ds.updated_at) }}</span>
                <span v-if="boundRules(ds).length"><icon name="link" :size="12"/>{{ boundRules(ds).length }} 条规则绑定</span>
                <span v-else><icon name="link" :size="12"/>暂无规则绑定</span>
              </div>
            </div>
            <div class="dataset-actions">
              <button class="btn btn-sm" @click="toggle(ds)">
                <icon :name="expanded[ds.id] ? 'chevronUp' : 'eye'" :size="14"/>{{ expanded[ds.id] ? '收起' : '查看数据' }}
              </button>
              <button class="btn btn-sm" @click="resetDataset(ds)" :disabled="busy[ds.id] === 'reset'">
                <icon name="refresh" :size="14" :class="{ spin: busy[ds.id] === 'reset' }"/>{{ busy[ds.id] === 'reset' ? '重置中…' : '重置数据' }}
              </button>
              <button class="btn btn-ghost btn-icon btn-sm danger-hover" title="删除数据集" :disabled="busy[ds.id] === 'delete'" @click="removeDataset(ds)">
                <icon name="trash" :size="15"/>
              </button>
            </div>
          </div>

          <div v-if="metaChips(ds).length" class="dataset-chips">
            <span v-for="c in metaChips(ds)" :key="c.label" class="dataset-chip">
              <b>{{ c.label }}</b><code>{{ c.value }}</code>
            </span>
          </div>

          <div v-if="boundRules(ds).length" class="dataset-bindings">
            <span class="field-label">绑定规则</span>
            <div class="dataset-binding-list">
              <button v-for="r in boundRules(ds)" :key="r.id" type="button" class="dataset-binding"
                :title="'打开规则：' + r.name" @click="actions.navigate('/rules/' + r.id)">
                <method-badge :method="r.mock && r.mock.method"/>
                <span class="dataset-binding-name">{{ r.name }}</span>
                <span v-if="ruleOpText(r)" class="dataset-binding-op">{{ ruleOpText(r) }}</span>
              </button>
            </div>
          </div>
          <div v-else class="dataset-unbound"><icon name="info" :size="14"/>暂无规则绑定此数据集。</div>

          <div v-if="expanded[ds.id]" class="dataset-detail">
            <section v-if="hasAdvanced(ds)" class="dataset-panel wide">
              <div class="dataset-panel-head">
                <div>
                  <h4>高级配置</h4>
                  <p>字段校验 / 组合唯一 / PATCH 白名单 / 约定 / 派生字段</p>
                </div>
                <button type="button" class="btn btn-sm btn-ghost" @click="copyContent(advancedText(ds), '高级配置')">
                  <icon name="copy" :size="13"/>复制
                </button>
              </div>
              <pre class="dataset-code">{{ advancedText(ds) }}</pre>
            </section>

            <section class="dataset-panel">
              <div class="dataset-panel-head">
                <div>
                  <h4>初始种子模板</h4>
                  <p>seed_template · 重置时按此重新生成</p>
                </div>
                <button type="button" class="btn btn-sm btn-ghost" @click="copyContent(seedText(ds.seed_template), '种子模板')">
                  <icon name="copy" :size="13"/>复制
                </button>
              </div>
              <pre class="dataset-code">{{ seedText(ds.seed_template) }}</pre>
            </section>

            <section class="dataset-panel">
              <div class="dataset-panel-head">
                <div>
                  <h4>当前数据记录</h4>
                  <p v-if="details[ds.id]">共 {{ fmtNumber(details[ds.id].total) }} 条，预览 {{ (details[ds.id].records || []).length }} 条</p>
                  <p v-else>最多预览 50 条</p>
                </div>
                <button v-if="details[ds.id]" type="button" class="btn btn-sm btn-ghost"
                  @click="copyContent(recordsText(ds.id), '记录预览')">
                  <icon name="copy" :size="13"/>复制
                </button>
              </div>
              <div v-if="detailLoading[ds.id]" class="dataset-panel-loading"><span class="spinner"></span>加载记录中…</div>
              <div v-else-if="detailError[ds.id]" class="alert alert-error"><icon name="alert" :size="16"/><span>{{ detailError[ds.id] }}</span></div>
              <pre v-else-if="details[ds.id]" class="dataset-code records">{{ recordsText(ds.id) }}</pre>
              <div v-else class="dataset-panel-empty">展开后加载记录预览。</div>
            </section>
          </div>
        </article>
      </div>
    </template>
  </div>`,
};
