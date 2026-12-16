import { state, actions } from '../store.js';
import { t } from '../i18n.js';
import { fmtDate, fmtClock, fmtRelative, fmtDuration, truncate, parseQuery, debounce } from '../utils.js';

const { computed, ref, watch, onMounted, onBeforeUnmount } = window.Vue;

const CACHE_LABELS = [
  { key: 'HIT', label: 'HIT', sub: '缓存命中', cls: 'hit' },
  { key: 'MISS', label: 'MISS', sub: '回源', cls: 'miss' },
  { key: 'BYPASS', label: 'BYPASS', sub: '绕过缓存', cls: 'bypass' },
  { key: 'PASS', label: 'PASS', sub: '未匹配', cls: 'pass' },
  { key: 'PASSTHROUGH', label: 'PASSTHROUGH', sub: '透传回源', cls: 'passthrough' },
  { key: 'FALLBACK', label: 'FALLBACK', sub: '默认响应', cls: 'fallback' },
];

export default {
  name: 'LogsView',
  setup() {
    const search = ref(state.logQuery || '');
    const selected = ref(null);
    const drawerOpen = computed(() => !!selected.value);

    const items = computed(() => state.logs || []);
    const total = computed(() => state.logTotal || 0);
    const counts = computed(() => state.logCounts || {});
    const page = computed(() => Math.floor(state.logOffset / state.logLimit) + 1);
    const pages = computed(() => Math.max(1, Math.ceil(total.value / state.logLimit)));
    const rangeStart = computed(() => (total.value ? state.logOffset + 1 : 0));
    const rangeEnd = computed(() => Math.min(state.logOffset + items.value.length, total.value));
    const hasFilters = computed(() => !!(search.value.trim() || state.logMethod || state.logCache));
    const selectedPath = computed(() => {
      const l = selected.value;
      if (!l) return '';
      return l.query ? l.path + '?' + l.query : l.path;
    });
    const selectedVars = computed(() => Object.entries(selected.value?.vars || {}).map(([name, value]) => ({ name, value })));
    const varsJSON = computed(() => JSON.stringify(selected.value?.vars || {}, null, 2));

    const doSearch = debounce(() => {
      const q = search.value.trim();
      if (q === state.logQuery) return;
      state.logQuery = q;
      state.logOffset = 0;
      actions.loadLogs({ silent: true });
    }, 320);
    watch(search, doSearch);

    function setCache(cache) {
      if (state.logCache === cache) return;
      state.logCache = cache;
      state.logOffset = 0;
      actions.loadLogs({ silent: true });
    }
    function setMethod() {
      state.logOffset = 0;
      actions.loadLogs({ silent: true });
    }
    function onLimit() {
      state.logOffset = 0;
      actions.loadLogs({ silent: true });
    }
    function prevPage() {
      if (state.logOffset <= 0) return;
      state.logOffset = Math.max(0, state.logOffset - state.logLimit);
      actions.loadLogs({ silent: true });
    }
    function nextPage() {
      if (state.logOffset + state.logLimit >= total.value) return;
      state.logOffset += state.logLimit;
      actions.loadLogs({ silent: true });
    }
    function logPath(l) {
      return l.query ? l.path + '?' + l.query : l.path;
    }
    function openLog(l) { selected.value = l; }
    function closeLog() { selected.value = null; }
    function resetFilters() {
      search.value = '';
      actions.resetLogFilters();
    }
    async function clearAll() {
      state.logOffset = 0;
      await actions.clearLogs();
    }
    function replay() {
      const l = selected.value;
      if (!l) return;
      actions.restoreHistory({
        method: l.method,
        path: l.path,
        params: parseQuery(l.query || ''),
        headers: [],
        bodyMode: 'none',
        body: '',
      });
      selected.value = null;
      actions.navigate('/console');
      actions.notify(t('已把日志请求填入调试台'), 'info', 1800);
    }
    function cacheExplain(cache) {
      switch (cache) {
        case 'HIT': return t('直接返回缓存响应');
        case 'MISS': return t('回源成功并写入缓存');
        case 'BYPASS': return t('命中规则但绕过缓存');
        case 'PASS': return t('没有规则匹配，直接返回 404');
        case 'PASSTHROUGH': return t('透传模式：每次都回源，并记录最新响应');
        case 'FALLBACK': return t('未命中缓存或回源失败，返回规则配置的默认响应');
        default: return t('未知状态');
      }
    }
    function editRule() {
      const id = selected.value?.rule_id;
      if (!id) return;
      selected.value = null;
      actions.navigate('/rules/' + encodeURIComponent(id));
    }
    function openRule(l) {
      if (!l.rule_id) return;
      actions.navigate('/rules/' + encodeURIComponent(l.rule_id));
    }
    function openCache() {
      const hash = selected.value?.key_hash;
      if (!hash) return;
      selected.value = null;
      actions.openCacheEntry(hash);
    }

    let timer = null;
    function stopTimer() {
      if (timer) {
        clearInterval(timer);
        timer = null;
      }
    }
    function startTimer() {
      stopTimer();
      if (state.logAuto) timer = setInterval(() => actions.loadLogs({ silent: true }), 8000);
    }
    watch(() => state.logAuto, startTimer);

    onMounted(() => {
      actions.loadLogs({ silent: false });
      if (!state.rulesLoaded) actions.loadRules({ silent: true });
      startTimer();
    });
    onBeforeUnmount(stopTimer);

    return {
      state, actions, search, selected, drawerOpen,
      items, total, counts, page, pages, rangeStart, rangeEnd, hasFilters, CACHE_LABELS,
      selectedPath, selectedVars, varsJSON,
      setCache, setMethod, onLimit, prevPage, nextPage,
      logPath, openLog, closeLog, resetFilters, clearAll, replay, editRule, openRule, openCache, cacheExplain,
      fmtDate, fmtClock, fmtRelative, fmtDuration, truncate,
    };
  },
  template: `
  <div class="view logs-view scroll-view">
    <header class="view-head">
      <div>
        <span class="eyebrow">{{ $t('请求追踪') }}</span>
        <h2>{{ $t('日志') }}</h2>
        <p>{{ $t('每一次匹配、回源、缓存命中、透传与默认响应都会留下记录。日志保存在 SQLite 中，支持分页查看。') }}</p>
      </div>
      <div class="view-actions">
        <label class="live-toggle" :class="{ on: state.logAuto }">
          <input type="checkbox" v-model="state.logAuto">
          <span class="live-dot"></span>
          <span>{{ $t('自动刷新') }}</span>
        </label>
        <button class="btn" @click="actions.loadLogs({ silent: false })"><icon name="refresh" :size="16" :class="{ spin: state.logsLoading }"/>{{ $t('刷新') }}</button>
        <button class="btn btn-danger" @click="clearAll"><icon name="trash" :size="16"/>{{ $t('清空日志') }}</button>
      </div>
    </header>

    <section class="log-stats">
      <button class="log-stat card" :class="{ active: state.logCache === '' }" @click="setCache('')">
        <span>{{ $t('全部') }}</span><strong>{{ counts.all }}</strong><small>{{ $t('当前筛选') }}</small>
      </button>
      <button v-for="c in CACHE_LABELS" :key="c.key" class="log-stat card" :class="[c.cls, { active: state.logCache === c.key }]" @click="setCache(c.key)">
        <span><i class="legend-dot" :class="c.cls"></i>{{ c.label }}</span><strong>{{ counts[c.key.toLowerCase()] || 0 }}</strong><small>{{ $t(c.sub) }}</small>
      </button>
      <div class="log-stat card errors">
        <span><icon name="alert" :size="13"/>{{ $t('异常') }}</span><strong>{{ counts.errors || 0 }}</strong><small>{{ $t('错误请求') }}</small>
      </div>
    </section>

    <div class="filter-bar card">
      <div class="search-box">
        <icon name="search" :size="16"/>
        <input v-model="search" class="search-input" :placeholder="$t('搜索路径、规则、错误…')">
        <button v-if="search" class="search-clear" @click="search = ''" :title="$t('清空')"><icon name="close" :size="13"/></button>
      </div>
      <select v-model="state.logMethod" class="select select-sm" @change="setMethod">
        <option value="">{{ $t('全部方法') }}</option><option>GET</option><option>POST</option><option>PUT</option><option>PATCH</option><option>DELETE</option><option>HEAD</option><option>OPTIONS</option>
      </select>
      <select v-model="state.logCache" class="select select-sm" @change="setCache(state.logCache)">
        <option value="">{{ $t('全部缓存状态') }}</option>
        <option v-for="c in CACHE_LABELS" :key="c.key" :value="c.key">{{ c.label }}</option>
      </select>
      <select v-model.number="state.logLimit" class="select select-sm" @change="onLimit">
        <option :value="20">{{ $t('20 条 / 页') }}</option><option :value="50">{{ $t('50 条 / 页') }}</option><option :value="100">{{ $t('100 条 / 页') }}</option>
      </select>
      <button v-if="hasFilters" class="btn btn-ghost btn-sm" @click="resetFilters">{{ $t('清空筛选') }}</button>
      <span class="toolbar-spacer"></span>
      <span class="live-note" v-if="state.logAuto"><span class="dot dot-live"></span>{{ $t('每 8 秒自动刷新') }}</span>
      <span class="muted small">{{ rangeStart }}–{{ rangeEnd }} / {{ total }}</span>
    </div>

    <div v-if="state.logsError" class="alert alert-error"><icon name="alert" :size="17"/><span>{{ state.logsError }}</span></div>

    <section class="card table-card">
      <loading-block v-if="state.logsLoading && !items.length" :rows="7"/>
      <div v-else-if="!items.length" class="card-empty">
        <empty-state icon="logs" :title="hasFilters ? $t('没有匹配的日志') : $t('还没有请求日志')" :description="hasFilters ? $t('换一个关键词或清空筛选条件。') : $t('通过代理发送请求后，这里会记录匹配与缓存过程。')">
          <button v-if="hasFilters" class="btn btn-sm" @click="resetFilters">{{ $t('清空筛选') }}</button>
          <button v-else class="btn btn-sm btn-primary" @click="actions.navigate('/console')">{{ $t('打开调试台') }}</button>
        </empty-state>
      </div>
      <div v-else class="table-wrap">
        <table class="table logs-table">
          <thead><tr><th>{{ $t('时间') }}</th><th>{{ $t('请求') }}</th><th>{{ $t('规则') }}</th><th>{{ $t('缓存') }}</th><th>{{ $t('状态') }}</th><th class="num">{{ $t('耗时') }}</th><th>{{ $t('错误') }}</th></tr></thead>
          <tbody>
            <tr v-for="l in items" :key="l.id" class="clickable" @click="openLog(l)">
              <td class="muted small nowrap" :title="fmtDate(l.ts)">
                <span class="mono">{{ fmtClock(l.ts) }}</span>
                <span class="log-relative">{{ fmtRelative(l.ts) }}</span>
              </td>
              <td class="path-cell">
                <div class="path-inner">
                  <method-badge :method="l.method"/>
                  <code class="mono ellipsis" :title="logPath(l)">{{ truncate(logPath(l), 56) }}</code>
                </div>
              </td>
              <td class="ellipsis" :title="$name(l.rule_name)">
                <button v-if="l.rule_id" class="link-btn" @click.stop="openRule(l)">{{ $name(l.rule_name) || l.rule_id.slice(0, 8) }}</button>
                <span v-else class="muted">{{ $name(l.rule_name) || '—' }}</span>
              </td>
              <td><cache-badge :cache="l.cache"/></td>
              <td><status-badge :status="l.status"/></td>
              <td class="num muted">{{ fmtDuration(l.duration_ms) }}</td>
              <td class="error-cell">
                <span v-if="l.error" class="error-flag" :title="l.error"><icon name="alert" :size="14"/><span class="error-text">{{ truncate(l.error, 28) }}</span></span>
                <span v-else class="muted">—</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <footer v-if="total" class="pager">
        <span class="muted small">{{ $t('第 {page} / {pages} 页 · 共 {total} 条', { page, pages, total }) }}</span>
        <div class="toolbar-spacer"></div>
        <button class="btn btn-sm" :disabled="state.logOffset <= 0" @click="prevPage"><icon name="chevronLeft" :size="14"/>{{ $t('上一页') }}</button>
        <button class="btn btn-sm" :disabled="state.logOffset + state.logLimit >= total" @click="nextPage">{{ $t('下一页') }}<icon name="chevronRight" :size="14"/></button>
      </footer>
    </section>

    <side-drawer :open="drawerOpen" :title="selected ? ($name(selected.rule_name) || $t('未匹配请求')) : $t('日志详情')" :subtitle="selected ? fmtDate(selected.ts) : ''" @close="closeLog">
      <template #eyebrow><span class="eyebrow">{{ $t('请求日志') }}</span></template>
      <template v-if="selected">
        <div class="drawer-meta-grid">
          <div><span>{{ $t('方法') }}</span><method-badge :method="selected.method"/></div>
          <div><span>{{ $t('状态') }}</span><status-badge :status="selected.status"/></div>
          <div><span>{{ $t('缓存') }}</span><cache-badge :cache="selected.cache"/></div>
          <div><span>{{ $t('耗时') }}</span><strong>{{ fmtDuration(selected.duration_ms) }}</strong></div>
          <div><span>{{ $t('规则') }}</span><strong>{{ $name(selected.rule_name) || $t('未匹配') }}</strong></div>
          <div><span>{{ $t('时间') }}</span><strong>{{ fmtClock(selected.ts) }}</strong></div>
        </div>
        <div class="detail-block">
          <div class="detail-block-head">
            <h4>{{ $t('请求地址') }}</h4>
            <copy-button :text="selectedPath" label="URL" icon-only/>
          </div>
          <code class="detail-code mono">{{ selectedPath }}</code>
        </div>
        <div v-if="selected.key_hash" class="detail-block">
          <div class="detail-block-head">
            <h4>{{ $t('缓存 Key') }}</h4>
            <div class="inline-actions">
              <copy-button :text="selected.key_hash" label="Key" icon-only/>
              <button class="btn btn-sm btn-ghost" @click="openCache"><icon name="database" :size="14"/>{{ $t('查看缓存') }}</button>
            </div>
          </div>
          <code class="detail-code mono clickable" :title="$t('点击查看缓存条目')" @click="openCache">{{ selected.key_hash }}</code>
        </div>
        <div v-if="selectedVars.length" class="detail-block">
          <div class="detail-block-head">
            <h4>{{ $t('命中变量') }}</h4>
            <copy-button :text="varsJSON" :label="$t('变量')" icon-only/>
          </div>
          <div class="vars-list">
            <span v-for="v in selectedVars" :key="v.name" class="var-pill">
              <b>{{ '$' + '{' + v.name + '}' }}</b><span>{{ v.value }}</span>
            </span>
          </div>
        </div>
        <div v-if="selected.error" class="detail-block">
          <h4>{{ $t('错误信息') }}</h4>
          <div class="alert alert-error"><icon name="alert" :size="17"/><span>{{ selected.error }}</span></div>
        </div>
        <div class="detail-block">
          <h4>{{ $t('说明') }}</h4>
          <p class="muted small">
            <strong>{{ selected.cache }}</strong>{{ $t('：') }}{{ cacheExplain(selected.cache) }}{{ $t('。') }}
          </p>
        </div>
      </template>
      <template #footer>
        <button class="btn" :disabled="!selected?.rule_id" @click="editRule"><icon name="edit" :size="15"/>{{ $t('编辑规则') }}</button>
        <button class="btn btn-primary" @click="replay"><icon name="play" :size="15"/>{{ $t('在调试台重放') }}</button>
        <div class="toolbar-spacer"></div>
        <button class="btn" @click="closeLog">{{ $t('关闭') }}</button>
      </template>
    </side-drawer>
  </div>`,
};