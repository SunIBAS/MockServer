import { state, actions, pageMeta } from '../store.js';
import { t } from '../i18n.js';
import {
  fmtNumber, fmtBytes, fmtClock, fmtRelative, fmtDuration, truncate,
  ruleMethod, ruleUpstreamMethod, ruleUpstreamURL, ttlLabel, countVars,
} from '../utils.js';

const { computed, onMounted } = window.Vue;

export default {
  name: 'OverviewView',
  setup() {
    const stats = computed(() => state.stats || {});
    const logs = computed(() => state.logs || []);
    const rules = computed(() => state.rules || []);
    const enabledRules = computed(() => rules.value.filter(r => r.enabled).length);
    const disabledRules = computed(() => rules.value.length - enabledRules.value);
    const hitRate = computed(() => {
      const s = stats.value;
      const denom = (s.hits || 0) + (s.misses || 0);
      return denom > 0 ? Math.round(((s.hits || 0) / denom) * 100) : 0;
    });
    const totalRequests = computed(() => {
      const s = stats.value;
      return (s.hits || 0) + (s.misses || 0) + (s.bypass || 0) + (s.pass || 0)
        + (s.passthrough || 0) + (s.fallback || 0);
    });
    const recentLogs = computed(() => logs.value.slice(0, 8));
    const topRules = computed(() => {
      return rules.value.slice().sort((a, b) => {
        if ((a.priority || 0) !== (b.priority || 0)) return (a.priority || 0) - (b.priority || 0);
        return (b.entry_count || 0) - (a.entry_count || 0);
      }).slice(0, 5);
    });
    const errorLogs = computed(() => logs.value.filter(l => l.error).slice(0, 3));
    const segments = computed(() => {
      const s = stats.value;
      const total = totalRequests.value;
      const raw = [
        { key: 'HIT', label: t('命中'), value: s.hits || 0, cls: 'seg-hit' },
        { key: 'MISS', label: t('回源'), value: s.misses || 0, cls: 'seg-miss' },
        { key: 'BYPASS', label: t('绕过'), value: s.bypass || 0, cls: 'seg-bypass' },
        { key: 'PASS', label: t('未匹配'), value: s.pass || 0, cls: 'seg-pass' },
        { key: 'PASSTHROUGH', label: t('透传'), value: s.passthrough || 0, cls: 'seg-passthrough' },
        { key: 'FALLBACK', label: t('默认响应'), value: s.fallback || 0, cls: 'seg-fallback' },
      ];
      return raw.map(x => ({ ...x, pct: total ? (x.value / total) * 100 : 0 }));
    });
    const origin = computed(() => location.origin);
    const page = pageMeta;

    function openRule(rule) {
      actions.navigate('/rules/' + encodeURIComponent(rule.id));
    }
    function newRule() {
      if (!state.groups.length) {
        actions.notify(t('请先创建规则分组，再新建规则'), 'error', 3600);
        actions.navigate('/rules');
        return;
      }
      actions.navigate('/rules/new');
    }
    function logPath(l) {
      return l.query ? l.path + '?' + l.query : l.path;
    }

    onMounted(() => {
      if (!state.rulesLoaded) actions.loadRules({ silent: true });
      if (!state.groupsLoaded) actions.loadGroups({ silent: true });
      if (!state.logs.length) actions.loadLogs({ silent: true });
      actions.loadStats({ silent: true });
    });

    return {
      state, actions, page,
      stats, logs, rules, enabledRules, disabledRules, hitRate, totalRequests,
      recentLogs, topRules, errorLogs, segments, origin,
      fmtNumber, fmtBytes, fmtClock, fmtRelative, fmtDuration, truncate,
      ruleMethod, ruleUpstreamMethod, ruleUpstreamURL, ttlLabel, countVars,
      openRule, newRule, logPath,
    };
  },
  template: `
  <div class="view overview-view">
    <section class="overview-hero card">
      <div class="hero-grid-bg"></div>
      <div class="hero-main">
        <span class="eyebrow"><span class="dot dot-live"></span> {{ $t('服务运行中') }} <span class="sep">/</span> <span class="mono">{{ origin }}</span></span>
        <h2>{{ $t('请求先被编排，再决定是否回源') }}</h2>
        <p>{{ $t('所有规则归入分组，统一通过 {path} 访问。匹配 URL、Query、Header 与 Body 后，再按正常 / 透传 / 拦截模式处理响应。', { path: '/redirect/{group}/path' }) }}</p>
        <div class="hero-actions">
          <button class="btn btn-primary" @click="actions.navigate('/console')"><icon name="terminal" :size="16"/>{{ $t('打开调试台') }}</button>
          <button class="btn" @click="newRule"><icon name="plus" :size="16"/>{{ $t('新建规则') }}</button>
          <button class="btn btn-ghost" @click="actions.refreshAll"><icon name="refresh" :size="16"/>{{ $t('刷新数据') }}</button>
        </div>
      </div>
      <div class="hero-score">
        <div class="rate-ring" :style="{ '--rate': hitRate + '%' }">
          <div class="rate-inner">
            <strong>{{ hitRate }}%</strong>
            <span>{{ $t('缓存命中率') }}</span>
          </div>
        </div>
        <div class="rate-legend">
          <span><i class="legend-dot hit"></i>HIT {{ fmtNumber(stats.hits) }}</span>
          <span><i class="legend-dot miss"></i>MISS {{ fmtNumber(stats.misses) }}</span>
        </div>
      </div>

      <div class="hero-stats">
        <div class="hero-stat">
          <span class="stat-icon tone-indigo"><icon name="rules" :size="17"/></span>
          <span class="hero-stat-body">
            <span class="hero-stat-label">{{ $t('规则总数') }}</span>
            <span class="hero-stat-value">{{ fmtNumber(stats.rules) }}</span>
            <span class="hero-stat-sub">{{ $t('{enabled} 条启用 · {disabled} 条停用', { enabled: enabledRules, disabled: disabledRules }) }}</span>
          </span>
        </div>
        <div class="hero-stat">
          <span class="stat-icon tone-cyan"><icon name="database" :size="17"/></span>
          <span class="hero-stat-body">
            <span class="hero-stat-label">{{ $t('缓存条目') }}</span>
            <span class="hero-stat-value">{{ fmtNumber(stats.entries) }}</span>
            <span class="hero-stat-sub">{{ $t('{size} 已存储', { size: fmtBytes(stats.total_bytes) }) }}</span>
          </span>
        </div>
        <div class="hero-stat">
          <span class="stat-icon tone-amber"><icon name="console" :size="17"/></span>
          <span class="hero-stat-body">
            <span class="hero-stat-label">{{ $t('请求总数') }}</span>
            <span class="hero-stat-value">{{ fmtNumber(totalRequests) }}</span>
            <span class="hero-stat-sub">{{ $t('{n} 透传 · {m} 默认响应', { n: fmtNumber(stats.passthrough), m: fmtNumber(stats.fallback) }) }}</span>
          </span>
        </div>
      </div>

      <div class="hero-foot">
        <div class="hero-meta">
          <span>{{ $t('监听 {origin}', { origin: origin }) }}</span>
          <span>{{ $t('{n} 个分组', { n: fmtNumber(stats.groups) }) }}</span>
        </div>
        <div class="hero-fact-actions">
          <button class="btn btn-sm" @click="actions.navigate('/rules')"><icon name="layers" :size="15"/>{{ $t('管理分组') }}</button>
          <button class="btn btn-sm" @click="actions.navigate('/cache')"><icon name="database" :size="15"/>{{ $t('管理缓存') }}</button>
          <button class="btn btn-sm" @click="actions.navigate('/logs')"><icon name="logs" :size="15"/>{{ $t('查看日志') }}</button>
        </div>
      </div>
    </section>

    <section class="card cache-composition">
      <header class="card-head">
        <div>
          <h3>{{ $t('请求构成') }}</h3>
          <p>{{ $t('最近日志累计的缓存行为分布') }}</p>
        </div>
        <button class="btn btn-ghost btn-sm" @click="actions.navigate('/logs')">{{ $t('查看日志') }}<icon name="arrowRight" :size="14"/></button>
      </header>
      <div class="cache-stack" :class="{ 'is-empty': totalRequests === 0 }">
        <template v-if="totalRequests">
          <span v-for="s in segments" :key="s.key" :class="s.cls" :style="{ width: s.pct + '%' }" :title="s.label + ' ' + s.value"></span>
        </template>
        <span v-else class="cache-stack-empty"></span>
      </div>
      <div class="cache-legend-row">
        <span v-for="s in segments" :key="s.key" class="cache-legend-item">
          <i :class="s.cls"></i>{{ s.label }} <strong>{{ fmtNumber(s.value) }}</strong>
          <em>{{ totalRequests ? Math.round(s.pct) + '%' : '0%' }}</em>
        </span>
      </div>
    </section>

    <div class="overview-columns three">
      <section class="card recent-card">
        <header class="card-head">
          <div>
            <h3>{{ $t('最近请求') }}</h3>
            <p>{{ $t('实时观察命中、回源与未匹配') }}</p>
          </div>
          <button class="btn btn-ghost btn-sm" @click="actions.loadLogs({ silent: false })"><icon name="refresh" :size="14" :class="{ spin: state.logsLoading }"/></button>
        </header>
        <div v-if="!recentLogs.length" class="card-empty">
          <empty-state icon="console" :title="$t('还没有请求')" :description="$t('去调试台构造一个请求，或查看规则示例。')">
            <button class="btn btn-sm btn-primary" @click="actions.navigate('/console')">{{ $t('打开调试台') }}</button>
          </empty-state>
        </div>
        <div v-else class="table-wrap compact-table">
          <table class="table recent-table">
            <thead><tr><th>{{ $t('时间') }}</th><th>{{ $t('请求') }}</th><th>{{ $t('规则') }}</th><th>{{ $t('缓存') }}</th><th>{{ $t('状态') }}</th></tr></thead>
            <tbody>
              <tr v-for="l in recentLogs" :key="l.id">
                <td class="muted nowrap">{{ fmtClock(l.ts) }}</td>
                <td class="path-cell">
                  <div class="path-inner">
                    <method-badge :method="l.method"/>
                    <span class="mono ellipsis" :title="logPath(l)">{{ truncate(logPath(l), 42) }}</span>
                  </div>
                </td>
                <td class="ellipsis" :title="$name(l.rule_name)">{{ $name(l.rule_name) || '—' }}</td>
                <td><cache-badge :cache="l.cache"/></td>
                <td><status-badge :status="l.status"/></td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <section class="card rules-mini-card">
        <header class="card-head">
          <div>
            <h3>{{ $t('规则概览') }}</h3>
            <p>{{ $t('按优先级与缓存量排序') }}</p>
          </div>
          <button class="btn btn-ghost btn-sm" @click="actions.navigate('/rules')">{{ $t('全部规则') }}<icon name="arrowRight" :size="14"/></button>
        </header>
        <div v-if="!topRules.length" class="card-empty">
          <empty-state icon="rules" :title="$t('还没有规则')" :description="$t('创建第一条规则，把本地请求映射到真实上游。')">
            <button class="btn btn-sm btn-primary" @click="actions.navigate('/rules/new')">{{ $t('新建规则') }}</button>
          </empty-state>
        </div>
        <div v-else class="mini-rule-list">
          <button v-for="r in topRules" :key="r.id" class="mini-rule" @click="openRule(r)">
            <span class="mini-rule-dot" :class="{ off: !r.enabled }"></span>
            <span class="mini-rule-body">
              <span class="mini-rule-title">{{ $name(r.name) }}</span>
              <span class="mini-rule-route">
                <method-badge :method="ruleMethod(r)"/>
                <span class="mono">{{ r.mock?.path || r.local_path || '/' }}</span>
              </span>
            </span>
            <span class="mini-rule-side">
              <span v-if="r.cache_enabled" class="tiny-chip"><icon name="database" :size="12"/>{{ ttlLabel(r.cache_ttl) }}</span>
              <span class="muted small">{{ $t('{n} 变量', { n: countVars(r) }) }}</span>
              <span class="muted small">{{ $t('{n} 缓存', { n: r.entry_count || 0 }) }}</span>
            </span>
          </button>
        </div>
      </section>

      <section class="card error-card">
        <header class="card-head">
          <div>
            <h3>{{ $t('需要关注') }}</h3>
            <p>{{ $t('最近带错误信息的请求') }}</p>
          </div>
          <span v-if="errorLogs.length" class="badge badge-red">{{ errorLogs.length }}</span>
        </header>
        <div v-if="!errorLogs.length" class="card-empty small-empty">
          <div class="all-good"><icon name="checkCircle" :size="19"/><span>{{ $t('最近没有错误请求') }}</span></div>
        </div>
        <div v-else class="error-list">
          <div v-for="l in errorLogs" :key="l.id" class="error-item">
            <status-badge :status="l.status"/>
            <div class="error-copy">
              <strong>{{ $name(l.rule_name) || $t('未匹配规则') }}</strong>
              <span class="mono">{{ truncate(logPath(l), 64) }}</span>
              <em>{{ truncate(l.error, 90) }}</em>
            </div>
            <span class="muted small nowrap">{{ fmtRelative(l.ts) }}</span>
          </div>
        </div>
      </section>
    </div>
  </div>`,
};
