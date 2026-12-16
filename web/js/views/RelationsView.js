import { state, actions } from '../store.js';
import { api } from '../api.js';
import { t, locale } from '../i18n.js';
import {
  fmtNumber, ruleMethod, ruleEffectivePath, ruleDatasetName, resolveRuleDataset, displayName,
} from '../utils.js';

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

export default {
  name: 'RelationsView',
  setup() {
    const datasets = ref([]);
    const rules = ref([]);
    const loading = ref(false);
    const loaded = ref(false);
    const error = ref('');
    const search = ref('');
    const groupFilter = ref('');
    const bindFilter = ref('all');
    const busy = reactive({});

    async function load({ silent = false } = {}) {
      if (!silent) loading.value = true;
      try {
        const [dsList, ruleList] = await Promise.all([api.datasets(), api.rules()]);
        datasets.value = Array.isArray(dsList) ? dsList : [];
        rules.value = Array.isArray(ruleList) ? ruleList : [];
        error.value = '';
      } catch (e) {
        error.value = e.message;
        if (!silent) actions.notify(t('加载关联关系失败：{msg}', { msg: e.message }), 'error');
      } finally {
        loading.value = false;
        loaded.value = true;
      }
    }

    function groupLabel(groupId) {
      if (!groupId) return t('未分组（全局）');
      const g = (state.groups || []).find(x => x.id === groupId);
      if (g) return displayName(g.name);
      const r = rules.value.find(x => x.group_id === groupId && x.group_name);
      if (r) return displayName(r.group_name);
      const ds = datasets.value.find(d => d.group_id === groupId && d.group_slug);
      return ds ? ds.group_slug : groupId;
    }

    const boundMap = computed(() => {
      const map = {};
      for (const ds of datasets.value) map[ds.id] = [];
      for (const r of rules.value) {
        const ds = resolveRuleDataset(r, datasets.value);
        if (ds && map[ds.id]) map[ds.id].push(r);
      }
      return map;
    });

    function bindingsFor(ds) {
      return boundMap.value[ds.id] || [];
    }

    const missingRules = computed(() => rules.value.filter(
      r => ruleDatasetName(r) && !resolveRuleDataset(r, datasets.value),
    ));

    const stats = computed(() => {
      const list = datasets.value;
      let used = 0;
      let global = 0;
      const boundRuleIds = new Set();
      for (const ds of list) {
        if (!ds.group_id) global++;
        const bound = boundMap.value[ds.id] || [];
        if (bound.length) used++;
        for (const r of bound) boundRuleIds.add(r.id);
      }
      return {
        datasets: list.length,
        global,
        boundRules: boundRuleIds.size,
        unused: list.length - used,
        missing: missingRules.value.length,
      };
    });

    const groupOptions = computed(() => {
      const seen = new Map();
      let hasGlobal = false;
      for (const ds of datasets.value) {
        if (ds.group_id) seen.set(ds.group_id, groupLabel(ds.group_id));
        else hasGlobal = true;
      }
      for (const r of rules.value) {
        if (r.group_id) seen.set(r.group_id, groupLabel(r.group_id));
      }
      const list = [...seen.entries()]
        .map(([id, label]) => ({ id, label }))
        .sort((a, b) => a.label.localeCompare(b.label, locale()));
      if (hasGlobal) list.push({ id: '__global', label: t('全局（未分组）') });
      return list;
    });

    const hasFilters = computed(() => !!search.value.trim() || !!groupFilter.value || bindFilter.value !== 'all');

    function resetFilters() {
      search.value = '';
      groupFilter.value = '';
      bindFilter.value = 'all';
    }

    const filteredDatasets = computed(() => {
      const q = search.value.trim().toLowerCase();
      return datasets.value.filter(ds => {
        if (groupFilter.value === '__global' && ds.group_id) return false;
        if (groupFilter.value && groupFilter.value !== '__global' && ds.group_id !== groupFilter.value) return false;
        const bound = bindingsFor(ds);
        if (bindFilter.value === 'bound' && !bound.length) return false;
        if (bindFilter.value === 'unbound' && bound.length) return false;
        if (!q) return true;
        if (String(ds.name || '').toLowerCase().includes(q)) return true;
        if (String(ds.group_slug || '').toLowerCase().includes(q)) return true;
        return bound.some(r => String(r.name || '').toLowerCase().includes(q)
          || String(r.local_path || '').toLowerCase().includes(q));
      });
    });

    const filteredMissing = computed(() => {
      const q = search.value.trim().toLowerCase();
      return missingRules.value.filter(r => {
        if (groupFilter.value === '__global') {
          if (r.group_id) return false;
        } else if (groupFilter.value && r.group_id !== groupFilter.value) {
          return false;
        }
        if (!q) return true;
        const dsName = ruleDatasetName(r).toLowerCase();
        return String(r.name || '').toLowerCase().includes(q)
          || dsName.includes(q)
          || String(r.local_path || '').toLowerCase().includes(q);
      });
    });

    function opOf(r) {
      const d = r.mock_response && r.mock_response.dataset;
      return (d && d.op) || '';
    }

    function opLabel(r) {
      const op = opOf(r);
      return OP_LABELS[op] ? t(OP_LABELS[op]) : (op || '—');
    }

    function pathOf(r) {
      return ruleEffectivePath(r);
    }

    function isFallbackRef(ds, r) {
      return !ds.group_id && !!r.group_id;
    }

    function nonMock(r) {
      return String(r.mode || 'normal') !== 'mock';
    }

    async function recreateDataset(r) {
      const name = ruleDatasetName(r);
      if (!name) return;
      const ok = await actions.askConfirm(
        t('数据集「{name}」当前不存在。按规则所属分组「{group}」重建一个空数据集（主键 id，种子模板 []）？字段规则、约定等高级配置需之后再通过 AI 或配置补全。', {
          name, group: groupLabel(r.group_id),
        }),
        { title: t('按规则重建数据集'), okText: t('重建') },
      );
      if (!ok) return;
      busy[r.id] = true;
      try {
        await api.createDataset({ group_id: r.group_id || '', name, id_field: 'id', seed_template: [] });
        actions.notify(t('数据集「{name}」已重建', { name }), 'success');
        await Promise.all([load({ silent: true }), actions.loadRules({ silent: true })]);
      } catch (e) {
        actions.notify(t('重建失败：{msg}', { msg: e.message }), 'error', 4800);
      } finally {
        busy[r.id] = false;
      }
    }

    onMounted(() => {
      load();
      if (!state.groupsLoaded) actions.loadGroups({ silent: true });
    });

    return {
      state, actions, datasets, rules, loading, loaded, error, search, groupFilter, bindFilter,
      busy, load, stats, groupOptions, hasFilters, resetFilters, filteredDatasets, filteredMissing,
      missingRules, bindingsFor, groupLabel, opOf, opLabel, pathOf, isFallbackRef, nonMock,
      ruleMethod, ruleDatasetName, recreateDataset, fmtNumber,
    };
  },
  template: `
  <div class="view relations-view scroll-view">
    <header class="view-head">
      <div>
        <span class="eyebrow"><icon name="link" :size="13"/>{{ $t('规则与数据集') }}</span>
        <h2>{{ $t('关联关系') }}</h2>
        <p>{{ $t('规则通过') }} <code class="mono">mock_response.dataset.name</code> {{ $t('逻辑引用数据集，没有外键、删除互不连带：一条规则最多引用一个数据集，一个数据集可被多条规则共享。运行时先找同分组同名数据集，找不到再回退到未分组的全局数据集。') }}</p>
      </div>
      <div class="view-actions">
        <button class="btn" @click="load()"><icon name="refresh" :size="16" :class="{ spin: loading }"/>{{ $t('刷新') }}</button>
      </div>
    </header>

    <div v-if="error" class="alert alert-error"><icon name="alert" :size="16"/><span>{{ error }}</span></div>

    <loading-block v-if="loading && !loaded" :rows="4"/>
    <div v-else-if="loaded && !datasets.length && !rules.length" class="card empty-card">
      <empty-state icon="link" :title="$t('还没有可展示的关联')"
        :description="$t('先在规则页创建规则，或在数据集页/通过 AI 声明数据集；声明后这里会列出每个数据集被哪些规则引用、哪些规则引用了不存在的数据集。')">
        <button class="btn" @click="load()"><icon name="refresh" :size="16"/>{{ $t('刷新') }}</button>
      </empty-state>
    </div>

    <template v-else>
      <div class="relation-stats">
        <div class="card mini-stat">
          <span>{{ $t('数据集') }}</span>
          <strong>{{ fmtNumber(stats.datasets) }}</strong>
          <small>{{ $t('{n} 个未分组（全局）', { n: stats.global }) }}</small>
        </div>
        <div class="card mini-stat">
          <span>{{ $t('已引用规则') }}</span>
          <strong>{{ fmtNumber(stats.boundRules) }}</strong>
          <small>{{ $t('最多引用一个数据集的规则数') }}</small>
        </div>
        <div class="card mini-stat">
          <span>{{ $t('未被引用数据集') }}</span>
          <strong>{{ fmtNumber(stats.unused) }}</strong>
          <small>{{ $t('没有规则解析到它') }}</small>
        </div>
        <div class="card mini-stat" :class="{ 'stat-danger': stats.missing > 0 }">
          <span>{{ $t('缺失引用') }}</span>
          <strong>{{ fmtNumber(stats.missing) }}</strong>
          <small>{{ $t('规则指向不存在的数据集') }}</small>
        </div>
      </div>

      <div class="card relation-toolbar">
        <label class="relation-search">
          <icon name="search" :size="15"/>
          <input v-model="search" class="input" :placeholder="$t('搜索数据集名称、规则名称或路径…')" spellcheck="false">
        </label>
        <select v-model="groupFilter" class="select relation-filter" :aria-label="$t('按分组筛选')">
          <option value="">{{ $t('全部分组') }}</option>
          <option v-for="g in groupOptions" :key="g.id" :value="g.id">{{ g.label }}</option>
        </select>
        <div class="relation-seg" role="group" :aria-label="$t('按绑定状态筛选')">
          <button type="button" :class="{ active: bindFilter === 'all' }" @click="bindFilter = 'all'">{{ $t('全部') }}</button>
          <button type="button" :class="{ active: bindFilter === 'bound' }" @click="bindFilter = 'bound'">{{ $t('已绑定') }}</button>
          <button type="button" :class="{ active: bindFilter === 'unbound' }" @click="bindFilter = 'unbound'">{{ $t('未绑定') }}</button>
        </div>
        <button v-if="hasFilters" type="button" class="btn btn-sm btn-ghost" @click="resetFilters"><icon name="close" :size="13"/>{{ $t('清除筛选') }}</button>
        <span class="relation-count">{{ $t('显示 {shown} / {total} 个数据集', { shown: filteredDatasets.length, total: datasets.length }) }}</span>
      </div>

      <div v-if="!datasets.length" class="card empty-card relation-empty">
        <empty-state icon="database" :title="$t('还没有数据集')"
          :description="$t('当前没有可被规则引用的数据集；在规则里绑定了数据集的规则会显示在下方「缺失数据集引用」中。')">
        </empty-state>
      </div>
      <div v-else-if="!filteredDatasets.length" class="card empty-card relation-empty">
        <empty-state icon="search" :title="$t('没有符合筛选的数据集')" :description="$t('调整搜索词或筛选条件后再试。')">
          <button class="btn btn-sm" @click="resetFilters">{{ $t('清除筛选') }}</button>
        </empty-state>
      </div>

      <div v-if="filteredDatasets.length" class="relation-list">
        <article v-for="ds in filteredDatasets" :key="ds.id" class="card relation-card">
          <div class="dataset-card-head">
            <div class="dataset-avatar"><icon name="database" :size="19"/></div>
            <div class="dataset-title">
              <div class="rule-title-row">
                <h3>{{ ds.name }}</h3>
                <span class="group-chip" :title="ds.group_id ? $t('所属分组') : $t('未分组：任意分组规则在找不到同分组同名数据集时会回退到这里')">
                  <icon name="layers" :size="12"/>
                  <code v-if="ds.group_slug" class="mono">{{ ds.group_slug }}</code>
                  <span v-else-if="ds.group_id">{{ groupLabel(ds.group_id) }}</span>
                  <span v-else>{{ $t('全局（未分组）') }}</span>
                </span>
                <span class="badge badge-green"><icon name="hash" :size="12"/>{{ $t('{n} 条记录', { n: fmtNumber(ds.record_count) }) }}</span>
                <span v-if="bindingsFor(ds).length" class="badge badge-info"><icon name="link" :size="12"/>{{ $t('被 {n} 条规则引用', { n: bindingsFor(ds).length }) }}</span>
                <span v-else class="badge badge-muted">{{ $t('未被引用') }}</span>
                <span v-if="!ds.group_id" class="badge badge-purple" :title="$t('全局数据集：同分组存在同名数据集时优先命中同分组，否则回退到这里')"><icon name="globe" :size="12"/>{{ $t('全局回退') }}</span>
              </div>
              <div class="dataset-sub">
                <span><icon name="key" :size="12"/>{{ $t('主键') }} {{ ds.id_field || 'id' }}</span>
                <span v-if="!ds.group_id">{{ $t('可被任意分组规则按名称回退引用') }}</span>
                <span v-else>{{ $t('只匹配同分组（{group}）的规则', { group: groupLabel(ds.group_id) }) }}</span>
              </div>
            </div>
            <div class="dataset-actions">
              <button type="button" class="btn btn-sm" @click="actions.navigate('/datasets')"><icon name="eye" :size="13"/>{{ $t('数据集页') }}</button>
            </div>
          </div>

          <div v-if="bindingsFor(ds).length" class="relation-table-wrap">
            <table class="table compact-table relation-table">
              <thead>
                <tr>
                  <th>{{ $t('引用规则') }}</th>
                  <th>{{ $t('请求路径') }}</th>
                  <th>{{ $t('数据集操作') }}</th>
                  <th>{{ $t('规则分组') }}</th>
                  <th>{{ $t('状态') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="r in bindingsFor(ds)" :key="r.id">
                  <td>
                    <button type="button" class="relation-rule-link" :title="$t('打开规则：{name}', { name: $name(r.name) })" @click="actions.navigate('/rules/' + r.id)">
                      <method-badge :method="ruleMethod(r)"/>
                      <span>{{ $name(r.name) }}</span>
                    </button>
                  </td>
                  <td><code class="mono relation-path" :title="pathOf(r)">{{ pathOf(r) }}</code></td>
                  <td><span class="badge badge-muted">{{ opLabel(r) }}</span></td>
                  <td>
                    <span class="relation-group">{{ groupLabel(r.group_id) }}</span>
                    <span v-if="isFallbackRef(ds, r)" class="badge badge-purple" :title="$t('规则所在分组没有同名数据集，回退引用了全局数据集')">{{ $t('回退') }}</span>
                  </td>
                  <td>
                    <span v-if="r.enabled" class="badge badge-green">{{ $t('启用') }}</span>
                    <span v-else class="badge badge-muted">{{ $t('停用') }}</span>
                    <span v-if="nonMock(r)" class="badge badge-amber" :title="$t('数据集操作只在 mode=mock 且未命中命名场景时执行')">{{ $t('非模拟模式') }}</span>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
          <div v-else class="dataset-unbound"><icon name="info" :size="14"/>{{ $t('暂无规则引用。可在规则编辑器（模拟模式）中为该规则绑定此数据集。') }}</div>
        </article>
      </div>

      <section v-if="missingRules.length" class="relation-missing-section">
        <div class="relation-section-head">
          <div>
            <h3><icon name="alert" :size="16"/>{{ $t('缺失数据集引用') }}</h3>
            <p>{{ $t('以下规则的') }} <code class="mono">mock_response.dataset.name</code> {{ $t('在当前分组和全局都没有对应数据集，请求时会返回') }} <code class="mono">404 DATASET_NOT_FOUND</code>{{ $t('。') }}</p>
          </div>
        </div>
        <div v-if="!filteredMissing.length" class="card empty-card relation-empty">
          <empty-state icon="filter" :title="$t('当前筛选下没有缺失引用')" :description="$t('调整搜索词或分组筛选后再试。')"/>
        </div>
        <div v-else class="card relation-table-wrap">
          <table class="table compact-table relation-table">
            <thead>
              <tr>
                <th>{{ $t('规则') }}</th>
                <th>{{ $t('请求路径') }}</th>
                <th>{{ $t('引用的数据集') }}</th>
                <th>{{ $t('规则分组') }}</th>
                <th>{{ $t('状态') }}</th>
                <th class="num">{{ $t('操作') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="r in filteredMissing" :key="r.id">
                <td>
                  <button type="button" class="relation-rule-link" :title="$t('打开规则：{name}', { name: r.name })" @click="actions.navigate('/rules/' + r.id)">
                    <method-badge :method="ruleMethod(r)"/>
                    <span>{{ r.name }}</span>
                  </button>
                </td>
                <td><code class="mono relation-path" :title="pathOf(r)">{{ pathOf(r) }}</code></td>
                <td><span class="badge badge-red"><icon name="database" :size="12"/>{{ ruleDatasetName(r) }}</span></td>
                <td><span class="relation-group">{{ groupLabel(r.group_id) }}</span></td>
                <td>
                  <span v-if="r.enabled" class="badge badge-green">{{ $t('启用') }}</span>
                  <span v-else class="badge badge-muted">{{ $t('停用') }}</span>
                  <span v-if="nonMock(r)" class="badge badge-amber" :title="$t('数据集操作只在 mode=mock 且未命中命名场景时执行')">{{ $t('非模拟模式') }}</span>
                </td>
                <td class="num">
                  <div class="relation-actions">
                    <button type="button" class="btn btn-sm" :disabled="busy[r.id]" @click="recreateDataset(r)">
                      <icon name="plus" :size="13"/>{{ busy[r.id] ? $t('重建中…') : $t('重建数据集') }}
                    </button>
                    <button type="button" class="btn btn-sm btn-ghost" @click="actions.navigate('/rules/' + r.id)">
                      <icon name="edit" :size="13"/>{{ $t('打开规则') }}
                    </button>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>
    </template>
  </div>`,
};
