import { api, sendRequest } from './api.js';
import { t } from './i18n.js';
import {
  uid, deepClone, splitURL, joinURL, parseQuery, headersToRows, rowsToHeaders,
  parseFormBody, formBodyFromRows, isNoBodyMethod, isJSON, copyText, modeMeta, fmtBytes, displayName,
} from './utils.js';

const { reactive, computed } = window.Vue;

const LS_THEME = 'mockserver.theme.v2';
const LS_HISTORY = 'mockserver.history.v2';
const HISTORY_MAX = 50;
const HISTORY_BODY_LIMIT = 48 << 10;
const HISTORY_STORE_LIMIT = 3.5 << 20;

function loadJSON(key, fallback) {
  try {
    const raw = localStorage.getItem(key);
    if (!raw) return fallback;
    const v = JSON.parse(raw);
    return v ?? fallback;
  } catch {
    return fallback;
  }
}

function saveJSON(key, value) {
  try { localStorage.setItem(key, JSON.stringify(value)); } catch { /* ignore */ }
}

function parseHash() {
  const raw = (location.hash || '#/overview').replace(/^#/, '');
  const clean = raw.startsWith('/') ? raw : '/' + raw;
  const parts = clean.split('/').filter(Boolean);
  const legacyGroups = parts[0] === 'groups';
  const name = legacyGroups ? 'rules' : (parts[0] || 'overview');
  if (!['overview', 'prompts', 'console', 'rules', 'datasets', 'relations', 'cache', 'logs', 'settings', 'help'].includes(name)) {
    return { name: 'overview', id: null, path: '/overview' };
  }
  if (name === 'rules' && parts[1] && !legacyGroups) {
    return { name: 'rule', id: decodeURIComponent(parts[1]), path: clean };
  }
  return { name, id: null, path: legacyGroups ? '/rules' : clean };
}

function createConsole() {
  return {
    method: 'GET',
    path: '/api/',
    params: [],
    headers: [{ id: uid('h'), enabled: true, name: 'Accept', value: 'application/json' }],
    bodyMode: 'none',
    body: '',
    tab: 'params',
    sending: false,
    response: null,
    requestPreview: null,
    responseTab: 'body',
    pretty: true,
    error: '',
    templateMode: false,
    templateRuleId: '',
    templateRuleName: '',
    templatePath: '',
    pathParams: [],
    history: loadJSON(LS_HISTORY, []),
  };
}

export const state = reactive({
  route: parseHash(),
  theme: loadJSON(LS_THEME, 'light'),
  stats: {
    rules: 0, entries: 0, total_bytes: 0,
    hits: 0, misses: 0, bypass: 0, pass: 0, hit_rate: 0,
  },
  statsLoading: false,
  statsError: '',
  groups: [],
  groupsLoading: false,
  groupsLoaded: false,
  groupsError: '',
  runtimeConfig: null,
  configLoading: false,
  sqliteDBs: [],
  sqliteLoading: false,
  sqliteError: '',
  migration: null,
  migrationLoading: false,
  rules: [],
  rulesLoading: false,
  rulesLoaded: false,
  rulesError: '',
  rulesGroup: '',
  entries: { total: 0, bytes: 0, items: [] },
  entriesLoading: false,
  entriesLimit: 20,
  entriesOffset: 0,
  entriesRule: '',
  entriesMethod: '',
  entriesQuery: '',
  logs: [],
  logsLoading: false,
  logAuto: false,
  logLimit: 20,
  logOffset: 0,
  logTotal: 0,
  logCounts: { all: 0, hit: 0, miss: 0, bypass: 0, pass: 0, passthrough: 0, fallback: 0, errors: 0 },
  logQuery: '',
  logMethod: '',
  logCache: '',
  logsError: '',
  toasts: [],
  confirm: null,
  console: createConsole(),
  ruleDraft: null,
  cacheJump: null,
});

let toastSeq = 0;

export function applyTheme() {
  const t = state.theme === 'dark' ? 'dark' : 'light';
  document.documentElement.dataset.theme = t;
  document.documentElement.style.colorScheme = t;
  const meta = document.querySelector('meta[name="theme-color"]');
  if (meta) meta.setAttribute('content', t === 'dark' ? '#0b0e14' : '#f4f6f8');
}

export function notify(message, type = 'success', ms = 3200) {
  const id = ++toastSeq;
  state.toasts.push({ id, message, type });
  if (state.toasts.length > 5) state.toasts.shift();
  setTimeout(() => {
    const i = state.toasts.findIndex(t => t.id === id);
    if (i >= 0) state.toasts.splice(i, 1);
  }, ms);
}

export function askConfirm(message, opts = {}) {
  return new Promise(resolve => {
    if (state.confirm && state.confirm.resolve) state.confirm.resolve(false);
    state.confirm = {
      title: opts.title || t('确认操作'),
      message,
      okText: opts.okText || t('确认'),
      cancelText: opts.cancelText || t('取消'),
      danger: opts.danger !== false,
      resolve,
    };
  });
}

export function resolveConfirm(ok) {
  const c = state.confirm;
  state.confirm = null;
  if (c && c.resolve) c.resolve(!!ok);
}

export async function copyToClipboard(text, label = t('内容')) {
  const ok = await copyText(text);
  if (ok) notify(t('{label}已复制', { label }), 'success', 1800);
  else notify(t('复制失败，请手动选择文本'), 'error');
  return ok;
}

export function openCacheEntry(keyHash) {
  if (!keyHash) return;
  state.cacheJump = { hash: keyHash, at: Date.now() };
  navigate('/cache');
}

function resetScroll() {
  window.scrollTo({ top: 0, behavior: 'auto' });
  // 应用主区域现在是独立的滚动容器，切换页面时同步回到顶部。
  const main = document.querySelector('.app-main');
  if (main) main.scrollTop = 0;
}

export function navigate(path) {
  const target = path.startsWith('/') ? path : '/' + path;
  const hash = '#' + target;
  if (location.hash === hash) {
    state.route = parseHash();
    resetScroll();
    return;
  }
  location.hash = hash;
}

function syncRoute() {
  state.route = parseHash();
  resetScroll();
}

window.addEventListener('hashchange', syncRoute);

export async function loadStats({ silent = true } = {}) {
  state.statsLoading = true;
  try {
    state.stats = await api.stats();
    state.statsError = '';
  } catch (e) {
    state.statsError = e.message;
    if (!silent) notify(e.message, 'error');
  } finally {
    state.statsLoading = false;
  }
}

export async function loadGroups({ silent = false } = {}) {
  state.groupsLoading = true;
  try {
    const list = await api.groups();
    state.groups = Array.isArray(list) ? list : [];
    state.groupsLoaded = true;
    state.groupsError = '';
    return state.groups;
  } catch (e) {
    state.groupsError = e.message;
    if (!silent) notify(e.message, 'error');
    return state.groups;
  } finally {
    state.groupsLoading = false;
  }
}

export async function createGroup(input) {
  try {
    const g = await api.createGroup(input);
    notify(t('分组已创建'));
    await Promise.all([loadGroups({ silent: true }), loadStats({ silent: true })]);
    return g;
  } catch (e) {
    notify(t('创建分组失败：{msg}', { msg: e.message }), 'error', 4600);
    return null;
  }
}

export async function updateGroup(id, input) {
  try {
    const g = await api.updateGroup(id, input);
    notify(t('分组已保存'));
    await Promise.all([loadGroups({ silent: true }), loadRules({ silent: true })]);
    return g;
  } catch (e) {
    notify(t('保存分组失败：{msg}', { msg: e.message }), 'error', 4600);
    return null;
  }
}

export async function deleteGroup(group) {
  const ok = await askConfirm(
    t('删除分组「{name}」？只有不包含规则的分组才能删除。', { name: displayName(group.name) }),
    { title: t('删除分组'), okText: t('删除') },
  );
  if (!ok) return false;
  try {
    await api.deleteGroup(group.id);
    notify(t('分组已删除'));
    if (state.rulesGroup === group.id) state.rulesGroup = '';
    await Promise.all([loadGroups({ silent: true }), loadStats({ silent: true })]);
    return true;
  } catch (e) {
    notify(t('删除失败：{msg}', { msg: e.message }), 'error', 4800);
    return false;
  }
}

export async function loadConfig({ silent = true, notifyOnError = false } = {}) {
  state.configLoading = true;
  try {
    state.runtimeConfig = await api.config();
    return state.runtimeConfig;
  } catch (e) {
    if (notifyOnError) notify(t('读取基础配置失败：{msg}', { msg: e.message }), 'error');
    return null;
  } finally {
    state.configLoading = false;
  }
}

export async function updateConfig(payload) {
  try {
    await api.updateConfig(payload);
    await loadConfig({ silent: true });
    return true;
  } catch (e) {
    notify(t('保存配置失败：{msg}', { msg: e.message }), 'error', 5200);
    return false;
  }
}

export async function clearAdminToken() {
  try {
    await api.clearAdminToken();
    notify(t('管理令牌已清除'));
    await loadConfig({ silent: true });
    return true;
  } catch (e) {
    notify(t('清除令牌失败：{msg}', { msg: e.message }), 'error');
    return false;
  }
}

export async function loadSQLiteDBs({ silent = true } = {}) {
  state.sqliteLoading = true;
  try {
    const list = await api.sqliteDBs();
    state.sqliteDBs = Array.isArray(list) ? list : [];
    state.sqliteError = '';
    return state.sqliteDBs;
  } catch (e) {
    state.sqliteError = e.message;
    if (!silent) notify(t('读取 SQLite 文件失败：{msg}', { msg: e.message }), 'error');
    return state.sqliteDBs;
  } finally {
    state.sqliteLoading = false;
  }
}

export async function createCacheDB(name, path) {
  try {
    const created = await api.createSQLiteDB({ name: name || '', path: path || '' });
    notify(t('缓存库已创建'));
    await loadSQLiteDBs({ silent: true });
    return created;
  } catch (e) {
    notify(t('创建缓存库失败：{msg}', { msg: e.message }), 'error', 5200);
    return null;
  }
}

export async function setDefaultCacheDB(db) {
  let impact = null;
  try {
    impact = await api.defaultPreview(db.id);
  } catch (e) {
    notify(t('读取默认库影响范围失败：{msg}', { msg: e.message }), 'error');
    return false;
  }
  let confirm = false;
  if (impact && impact.groups > 0) {
    confirm = await askConfirm(
      t('切换默认库会影响 {groups} 个尚未绑定缓存库的历史分组（{entries} 条缓存，{size}）。建议先把这些分组迁移到目标库再切换；确认后默认库切换不会改动已有分组的绑定。', {
        groups: impact.groups, entries: impact.entries, size: fmtBytes(impact.bytes || 0),
      }),
      { title: t('切换默认缓存库'), okText: t('仍然切换'), danger: true },
    );
    if (!confirm) return false;
  }
  try {
    await api.setDefaultSQLiteDB(db.id, confirm);
    notify(t('已把「{name}」设为默认缓存库（只影响以后新建的分组）', { name: displayName(db.name) }));
    await Promise.all([loadSQLiteDBs({ silent: true }), loadGroups({ silent: true })]);
    return true;
  } catch (e) {
    notify(t('设置默认库失败：{msg}', { msg: e.message }), 'error');
    return false;
  }
}

// loadMigrationState 读取未完成的迁移。页面刷新后也能看到横幅并恢复。
export async function loadMigrationState({ silent = true } = {}) {
  state.migrationLoading = true;
  try {
    const res = await api.migrationState();
    state.migration = res && res.pending ? res.migration : null;
    return state.migration;
  } catch (e) {
    if (!silent) notify(t('读取迁移状态失败：{msg}', { msg: e.message }), 'error');
    return state.migration;
  } finally {
    state.migrationLoading = false;
  }
}

// resumeMigration 从复制阶段整段重跑未完成的迁移（各步幂等，失败保留源数据与旧绑定）。
export async function resumeMigration() {
  try {
    const res = await api.resumeMigration();
    notify(t('迁移已恢复并完成：{entries} 条缓存，{size}', { entries: res.entries, size: fmtBytes(res.bytes || 0) }));
    await Promise.all([
      loadMigrationState({ silent: true }), loadGroups({ silent: true }),
      loadSQLiteDBs({ silent: true }), loadStats({ silent: true }),
    ]);
    return true;
  } catch (e) {
    notify(t('恢复迁移失败（源数据与旧绑定仍保留）：{msg}', { msg: e.message }), 'error', 7200);
    await loadMigrationState({ silent: true });
    return false;
  }
}

// checkpointWAL 把各库 WAL 合并回主文件，便于停机后只复制 .db 文件。
export async function checkpointWAL() {
  try {
    await api.checkpointWAL();
    notify(t('WAL 已合并回主文件，现在可停机备份 .db'));
    return true;
  } catch (e) {
    notify(t('WAL 合并失败：{msg}', { msg: e.message }), 'error');
    return false;
  }
}

export async function deleteCacheDB(db) {
  const ok = await askConfirm(
    t('移除「{name}」的登记？只删除登记行，不删除磁盘上的物理文件；该库已无分组绑定时才可移除。', { name: displayName(db.name) }),
    { title: t('删除缓存库登记'), okText: t('删除登记') },
  );
  if (!ok) return false;
  try {
    await api.deleteSQLiteDB(db.id);
    notify(t('缓存库登记已删除（物理文件保留）'));
    await Promise.all([loadSQLiteDBs({ silent: true }), loadGroups({ silent: true })]);
    return true;
  } catch (e) {
    notify(t('删除登记失败：{msg}', { msg: e.message }), 'error', 5200);
    return false;
  }
}

export async function migrateGroupCache(group, targetDbId) {
  // 已有未完成迁移时不允许再发起：必须先恢复原目标，避免 A→B 中断后改 A→C。
  if (state.migration) {
    notify(t('有未完成的缓存迁移，请先在设置页恢复完成，再改绑分组'), 'error', 5600);
    return false;
  }
  const targetName = targetDbId
    ? (displayName(state.sqliteDBs.find(d => d.id === targetDbId)?.name) || t('目标缓存库'))
    : t('默认缓存库');
  let preview = null;
  try {
    preview = await api.groupCachePreview(group.id, targetDbId);
  } catch (e) {
    notify(t('读取迁移预览失败：{msg}', { msg: e.message }), 'error');
    return false;
  }
  const ok = await askConfirm(
    t('将分组「{name}」的全部缓存（{entries} 条，{size}）迁移到「{target}」？迁移期间该组缓存写入会暂时被拒绝（请求仍正常回源），确认后开始搬移。', {
      name: displayName(group.name), entries: preview.entries, size: fmtBytes(preview.bytes || 0), target: targetName,
    }),
    { title: t('切换缓存库'), okText: t('开始迁移') },
  );
  if (!ok) return false;
  try {
    const res = await api.migrateGroupDB(group.id, targetDbId);
    notify(t('迁移完成：{entries} 条缓存已搬到「{target}」', { entries: res.entries, target: targetName }));
    await Promise.all([
      loadGroups({ silent: true }), loadSQLiteDBs({ silent: true }),
      loadStats({ silent: true }), loadEntries({ silent: true }),
      loadMigrationState({ silent: true }),
    ]);
    return true;
  } catch (e) {
    notify(t('迁移失败（源数据与旧绑定已保留）：{msg}', { msg: e.message }), 'error', 7200);
    await loadMigrationState({ silent: true });
    return false;
  }
}

export async function loadRules({ silent = false } = {}) {
  state.rulesLoading = true;
  try {
    const list = await api.rules();
    state.rules = Array.isArray(list) ? list : [];
    state.rulesLoaded = true;
    state.rulesError = '';
    return state.rules;
  } catch (e) {
    state.rulesError = e.message;
    if (!silent) notify(e.message, 'error');
    return state.rules;
  } finally {
    state.rulesLoading = false;
  }
}

export async function loadEntries({ silent = true } = {}) {
  state.entriesLoading = true;
  try {
    const data = await api.entries({
      limit: state.entriesLimit,
      offset: state.entriesOffset,
      ruleId: state.entriesRule,
      method: state.entriesMethod,
      q: state.entriesQuery,
    });
    state.entries = {
      total: data?.total || 0,
      bytes: data?.bytes || 0,
      items: Array.isArray(data?.items) ? data.items : [],
    };
    // 删除后当前页可能越界，自动回退。
    if (!state.entries.items.length && state.entries.total > 0 && state.entriesOffset > 0) {
      state.entriesOffset = Math.max(0, Math.floor((state.entries.total - 1) / state.entriesLimit) * state.entriesLimit);
      return loadEntries({ silent });
    }
  } catch (e) {
    if (!silent) notify(e.message, 'error');
  } finally {
    state.entriesLoading = false;
  }
}

export async function loadLogs({ silent = true } = {}) {
  state.logsLoading = true;
  try {
    const data = await api.logs({
      limit: state.logLimit,
      offset: state.logOffset,
      q: state.logQuery,
      method: state.logMethod,
      cache: state.logCache,
    });
    const items = Array.isArray(data?.items) ? data.items : [];
    state.logs = items;
    state.logTotal = data?.total || 0;
    if (data?.counts) state.logCounts = { ...state.logCounts, ...data.counts };
    state.logsError = '';
    // 删除或筛选后当前页可能越界，自动回退。
    if (!items.length && state.logTotal > 0 && state.logOffset > 0) {
      state.logOffset = Math.max(0, Math.floor((state.logTotal - 1) / state.logLimit) * state.logLimit);
      return loadLogs({ silent });
    }
  } catch (e) {
    state.logsError = e.message;
    if (!silent) notify(e.message, 'error');
  } finally {
    state.logsLoading = false;
  }
}

export function resetLogFilters() {
  state.logQuery = '';
  state.logMethod = '';
  state.logCache = '';
  state.logOffset = 0;
  return loadLogs({ silent: true });
}

export async function refreshAll() {
  await Promise.allSettled([
    loadStats({ silent: true }),
    loadGroups({ silent: true }),
    loadRules({ silent: true }),
    loadLogs({ silent: true }),
    loadMigrationState({ silent: true }),
  ]);
  if (state.route.name === 'cache') await loadEntries({ silent: true });
}

export async function toggleRule(rule) {
  const next = deepClone(rule);
  next.enabled = !rule.enabled;
  try {
    const saved = await api.updateRule(rule.id, next);
    const i = state.rules.findIndex(r => r.id === rule.id);
    if (i >= 0) state.rules[i] = saved;
    notify(saved.enabled ? t('规则已启用') : t('规则已停用'));
    await Promise.all([loadStats({ silent: true }), loadEntries({ silent: true })]);
    return saved;
  } catch (e) {
    notify(t('切换失败：{msg}', { msg: e.message }), 'error');
    return null;
  }
}

export async function setRuleMode(rule, mode) {
  const nextMode = ['normal', 'passthrough', 'intercept', 'mock'].includes(mode) ? mode : 'normal';
  if ((rule.mode || 'normal') === nextMode) return rule;
  const next = deepClone(rule);
  next.mode = nextMode;
  try {
    const saved = await api.updateRule(rule.id, next);
    const i = state.rules.findIndex(r => r.id === rule.id);
    if (i >= 0) state.rules[i] = saved;
    notify(t('运行模式已切换为「{mode}」', { mode: modeMeta(nextMode).label }));
    if (nextMode === 'intercept' && !(saved.fallback && saved.fallback.enabled)) {
      notify(t('拦截模式未配置“失败默认响应”：未命中缓存时会返回 502'), 'info', 4600);
    }
    return saved;
  } catch (e) {
    notify(t('切换模式失败：{msg}', { msg: e.message }), 'error');
    return null;
  }
}

export async function setRuleMockScenario(rule, scenarioId) {
  const next = deepClone(rule);
  if (!next.mock_response) next.mock_response = { status: 200, content_type: 'application/json; charset=utf-8', body: '{}' };
  next.mock_response.active_scenario = String(scenarioId || '');
  try {
    const saved = await api.updateRule(rule.id, next);
    const i = state.rules.findIndex(r => r.id === rule.id);
    if (i >= 0) state.rules[i] = saved;
    const label = scenarioId ? ((saved.mock_response?.scenarios || []).find(s => s.id === scenarioId)?.name || scenarioId) : t('默认响应');
    notify(t('模拟场景已切换为「{label}」', { label }));
    return saved;
  } catch (e) {
    notify(t('切换场景失败：{msg}', { msg: e.message }), 'error');
    return null;
  }
}

// markRuleAsWebSocket 一键把规则标记为 WebSocket：没有对话组时改用透传并录制，握手固定 GET。
export async function markRuleAsWebSocket(rule) {
  let fresh = rule;
  try {
    const list = await api.rules();
    fresh = list.find(r => r.id === rule.id) || rule;
  } catch { /* 拉取失败时沿用当前对象 */ }
  const next = deepClone(fresh);
  const ws = next.ws && typeof next.ws === 'object' ? next.ws : {};
  ws.enabled = true;
  ws.groups = Array.isArray(ws.groups) ? ws.groups : [];
  ws.unsolicited = Array.isArray(ws.unsolicited) ? ws.unsolicited : [];
  next.ws = ws;
  const hasScript = ws.groups.length > 0 || ws.unsolicited.length > 0;
  const switched = !hasScript && next.mode !== 'passthrough';
  if (switched) next.mode = 'passthrough';
  let methodFixed = false;
  if (next.mock) {
    const method = String(next.mock.method || '').toUpperCase();
    const hasGet = method === '*' || method.split(',').some(x => x.trim() === 'GET');
    if (!hasGet) {
      next.mock.method = 'GET';
      next.methods = ['GET'];
      methodFixed = true;
    }
  }
  try {
    const saved = await api.updateRule(rule.id, next);
    const i = state.rules.findIndex(r => r.id === rule.id);
    if (i >= 0) state.rules[i] = saved;
    const extra = [];
    if (switched) extra.push(t('已切换为透传'));
    if (methodFixed) extra.push(t('握手方法改为 GET'));
    notify(extra.length ? t('已标记为 WebSocket：{extra}', { extra: extra.join(t('、')) }) : t('已标记为 WebSocket'), 'success', 3800);
    return saved;
  } catch (e) {
    notify(t('标记 WebSocket 失败：{msg}', { msg: e.message }), 'error', 4600);
    return null;
  }
}

export async function exportPack(payload) {
  try {
    const blob = await api.exportPack(payload);
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = 'redirect.pack';
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 2000);
    notify(t('已导出 redirect.pack'));
    return true;
  } catch (e) {
    notify(t('导出失败：{msg}', { msg: e.message }), 'error', 4600);
    return false;
  }
}

export async function importPack(file) {
  try {
    const res = await api.importPack(file);
    const skipped = res && res.skipped_entries
      ? t('，跳过 {n} 条过期或未匹配的缓存', { n: res.skipped_entries })
      : '';
    notify(t('导入完成：{groups} 个分组 · {rules} 条规则 · {entries} 条缓存{skipped}', {
      groups: res.groups, rules: res.rules, entries: res.entries, skipped,
    }), 'success', 5200);
    await Promise.all([
      loadGroups({ silent: true }), loadRules({ silent: true }),
      loadStats({ silent: true }), loadEntries({ silent: true }),
    ]);
    return res;
  } catch (e) {
    notify(t('导入失败：{msg}', { msg: e.message }), 'error', 6200);
    return null;
  }
}

export async function duplicateRule(rule, name = '', upstreamURL = '') {
  try {
    const created = await api.duplicateRule(rule.id, name, upstreamURL);
    notify(t('已创建规则副本：{name}', { name: created.name }));
    await Promise.all([loadRules({ silent: true }), loadGroups({ silent: true }), loadStats({ silent: true })]);
    return created;
  } catch (e) {
    notify(t('复制规则失败：{msg}', { msg: e.message }), 'error', 4600);
    return null;
  }
}

export async function deleteRule(rule) {
  let dsNote = '';
  const dset = rule.mock_response && rule.mock_response.dataset;
  if (dset && dset.name) {
    const others = (state.rules || []).filter(r => r.id !== rule.id
      && r.mock_response && r.mock_response.dataset
      && r.mock_response.dataset.name === dset.name
      && (!rule.group_id || r.group_id === rule.group_id));
    dsNote = others.length
      ? t(' 绑定数据集「{name}」仍被其他 {n} 条规则引用，不会被删除。', { name: dset.name, n: others.length })
      : t(' 绑定数据集「{name}」会保留，可在数据集页单独重置或删除。', { name: dset.name });
  }
  const ok = await askConfirm(
    t('删除规则「{name}」？该规则的缓存条目也会一并删除，此操作不可撤销。{note}', { name: displayName(rule.name), note: dsNote }),
    { title: t('删除规则'), okText: t('删除') },
  );
  if (!ok) return false;
  try {
    await api.deleteRule(rule.id);
    notify(t('规则已删除'));
    if (state.entriesRule === rule.id) state.entriesRule = '';
    await Promise.all([loadRules({ silent: true }), loadGroups({ silent: true }), loadStats({ silent: true }), loadEntries({ silent: true })]);
    return true;
  } catch (e) {
    notify(t('删除失败：{msg}', { msg: e.message }), 'error');
    return false;
  }
}

export async function flushCache(ruleId = '') {
  const rule = state.rules.find(r => r.id === ruleId);
  const msg = rule ? t('清空规则「{name}」的全部缓存？', { name: displayName(rule.name) }) : t('清空全部缓存？');
  const ok = await askConfirm(msg, { title: t('清空缓存'), okText: t('清空') });
  if (!ok) return false;
  try {
    const r = await api.flush(ruleId);
    notify(t('已删除 {n} 条缓存', { n: r.deleted || 0 }));
    await Promise.all([loadEntries({ silent: true }), loadStats({ silent: true }), loadRules({ silent: true })]);
    return true;
  } catch (e) {
    notify(t('清空失败：{msg}', { msg: e.message }), 'error');
    return false;
  }
}

export async function deleteEntry(hash) {
  const ok = await askConfirm(t('删除这条缓存？下一次相同请求将重新回源。'), { title: t('删除缓存'), okText: t('删除') });
  if (!ok) return false;
  try {
    await api.deleteEntry(hash);
    notify(t('缓存已删除'));
    await Promise.all([loadEntries({ silent: true }), loadStats({ silent: true }), loadRules({ silent: true })]);
    return true;
  } catch (e) {
    notify(t('删除失败：{msg}', { msg: e.message }), 'error');
    return false;
  }
}

// batchDeleteEntries 删除匹配筛选条件的缓存；payload 由 CacheView 的批量清理弹窗组装。
export async function batchDeleteEntries(payload) {
  try {
    const res = await api.batchDeleteEntries(payload);
    await Promise.all([loadEntries({ silent: true }), loadStats({ silent: true }), loadRules({ silent: true })]);
    return res;
  } catch (e) {
    notify(t('批量清理失败：{msg}', { msg: e.message }), 'error', 5200);
    return null;
  }
}

export function setTheme(theme) {
  state.theme = theme === 'dark' ? 'dark' : 'light';
  saveJSON(LS_THEME, state.theme);
  applyTheme();
}

export function toggleTheme() {
  setTheme(state.theme === 'dark' ? 'light' : 'dark');
}

export function resolveConsolePath(c = state.console) {
  if (!c?.templateMode) return String(c?.path || '/');
  let out = String(c.templatePath || '/');
  for (const p of c.pathParams || []) {
    const name = String(p.name || '');
    if (!name) continue;
    const v = String(p.value ?? '');
    out = out.split('${' + name + '}').join(v).split('${*' + name + '}').join(v);
  }
  return out;
}

export function unlockConsolePath() {
  const c = state.console;
  if (!c.templateMode) return;
  c.path = resolveConsolePath(c);
  c.templateMode = false;
  c.templateRuleId = '';
  c.templateRuleName = '';
  c.templatePath = '';
  c.pathParams = [];
  if (c.tab === 'path') c.tab = 'params';
}

export function extractConsoleQuery() {
  const c = state.console;
  if (c.templateMode) return false;
  const raw = String(c.path || '');
  if (!raw.includes('?')) return false;
  const split = splitURL(raw);
  c.path = split.path || '/';
  c.params = split.params;
  c.tab = 'params';
  return true;
}

export function consoleURL(c = state.console) {
  const path = resolveConsolePath(c);
  if (path.includes('?')) return path || '/';
  return joinURL(path || '/', c.params);
}

export function buildCurl(c = state.console) {
  const method = String(c.method || 'GET').toUpperCase();
  const url = consoleURL(c);
  const headers = rowsToHeaders(c.headers);
  const parts = [`curl -i -X ${method}`, shellQuote(url)];
  for (const [k, v] of Object.entries(headers)) parts.push(`-H ${shellQuote(k + ': ' + v)}`);
  if (c.bodyMode !== 'none' && c.body && !isNoBodyMethod(method)) {
    parts.push(`--data-raw ${shellQuote(c.body)}`);
  }
  return parts.join(' ');
}

function shellQuote(s) {
  return "'" + String(s ?? '').replace(/'/g, `'\\''`) + "'";
}

function pushHistory(item, extra = {}) {
  const c = state.console;
  const entry = {
    id: uid('hist'),
    ts: new Date().toISOString(),
    ...deepClone(item),
    ...deepClone(extra),
  };
  c.history.unshift(entry);
  c.history = c.history.slice(0, HISTORY_MAX);
  // 响应快照可能很大：超出 localStorage 预算时丢弃最旧记录。
  while (c.history.length > 1 && JSON.stringify(c.history).length > HISTORY_STORE_LIMIT) {
    c.history.pop();
  }
  saveJSON(LS_HISTORY, c.history);
}

function snapshotResponse(res) {
  const body = String(res.body ?? '');
  const truncated = body.length > HISTORY_BODY_LIMIT;
  return {
    ok: res.ok,
    status: res.status,
    statusText: res.statusText,
    headers: res.headers,
    body: truncated ? body.slice(0, HISTORY_BODY_LIMIT) : body,
    bodyTruncated: truncated,
    duration: res.duration,
    size: res.size,
    url: res.url,
    cache: res.cache,
    cacheKey: res.cacheKey,
    contentType: res.contentType,
  };
}

function consoleSnapshot(c, { method, url, headers, body, bodyMode }) {
  return {
    templateMode: c.templateMode,
    templateRuleId: c.templateRuleId,
    templateRuleName: c.templateRuleName,
    templatePath: c.templatePath,
    pathParams: deepClone(c.pathParams),
    requestPreview: deepClone(c.requestPreview || { method, url, headers, body, bodyMode }),
    pretty: c.pretty,
    tab: c.tab,
  };
}

export function clearHistory() {
  state.console.history = [];
  saveJSON(LS_HISTORY, []);
}

export function restoreHistory(item) {
  const c = state.console;
  const snap = deepClone(item);
  c.method = snap.method || 'GET';
  c.templateMode = !!snap.templateMode;
  c.templateRuleId = snap.templateRuleId || '';
  c.templateRuleName = snap.templateRuleName || '';
  c.templatePath = snap.templatePath || '';
  c.pathParams = (snap.pathParams || []).map(p => ({ id: uid('p'), name: p.name || '', value: p.value ?? '' }));
  c.path = c.templateMode ? (c.templatePath || snap.path || '/') : (snap.path || '/');
  c.params = (snap.params || []).map(p => ({ id: uid('p'), enabled: p.enabled !== false, name: p.name || '', value: p.value ?? '' }));
  c.headers = (snap.headers || []).map(h => ({ id: uid('h'), enabled: h.enabled !== false, name: h.name || '', value: h.value ?? '' }));
  c.bodyMode = snap.bodyMode || 'none';
  c.body = snap.body || '';
  c.response = snap.response ? deepClone(snap.response) : null;
  c.requestPreview = snap.requestPreview ? deepClone(snap.requestPreview) : null;
  c.pretty = snap.pretty !== false;
  c.error = snap.error || '';
  c.responseTab = 'body';
  if (c.templateMode && c.pathParams.length) c.tab = 'path';
  else c.tab = c.bodyMode !== 'none' && c.body ? 'body' : 'params';
}

export async function sendConsole() {
  const c = state.console;
  if (c.sending) return null;
  let rawPath = String(c.path || '').trim();
  if (!rawPath) {
    notify(t('请输入请求路径'), 'error');
    return null;
  }
  if (!c.templateMode && rawPath.includes('?')) {
    const split = splitURL(rawPath);
    c.path = split.path;
    c.params = split.params;
    rawPath = split.path;
  }
  if (c.templateMode) {
    const missing = (c.pathParams || []).find(p => !String(p.value ?? '').trim());
    if (missing) {
      c.tab = 'path';
      notify(t('请填写路径参数 {name}', { name: '${' + missing.name + '}' }), 'error', 4200);
      return null;
    }
  }
  const sendPath = c.templateMode ? resolveConsolePath(c) : rawPath;
  const method = String(c.method || 'GET').toUpperCase();
  const url = joinURL(sendPath, c.params);
  const headers = rowsToHeaders(c.headers);
  const hasBody = c.bodyMode !== 'none' && !!c.body && !isNoBodyMethod(method);
  if (hasBody) {
    const hasCT = Object.keys(headers).some(k => k.toLowerCase() === 'content-type');
    if (!hasCT) {
      if (c.bodyMode === 'json') headers['Content-Type'] = 'application/json';
      else if (c.bodyMode === 'form') headers['Content-Type'] = 'application/x-www-form-urlencoded';
      else headers['Content-Type'] = 'text/plain; charset=utf-8';
    }
  }
  c.sending = true;
  c.error = '';
  c.response = null;
  c.responseTab = 'body';
  c.requestPreview = { method, url, headers: { ...headers }, body: hasBody ? c.body : '', bodyMode: c.bodyMode };
  try {
    const res = await sendRequest({ method, url, headers, body: hasBody ? c.body : '' });
    c.response = res;
    c.pretty = isJSON(res.body, res.contentType);
    const base = {
      method, path: sendPath,
      params: deepClone(c.params), headers: deepClone(c.headers),
      bodyMode: c.bodyMode, body: hasBody ? c.body : '',
      status: res.status, cache: res.cache, duration: Math.round(res.duration),
      error: '',
    };
    pushHistory(base, {
      ...consoleSnapshot(c, { method, url, headers, body: hasBody ? c.body : '', bodyMode: c.bodyMode }),
      response: snapshotResponse(res),
    });
    setTimeout(() => {
      loadStats({ silent: true });
      state.logOffset = 0;
      loadLogs({ silent: true });
    }, 220);
    return res;
  } catch (e) {
    c.error = e.message || t('请求失败');
    const base = {
      method, path: sendPath,
      params: deepClone(c.params), headers: deepClone(c.headers),
      bodyMode: c.bodyMode, body: hasBody ? c.body : '',
      status: 0, cache: '', duration: Math.round(e.duration || 0),
      error: c.error,
    };
    pushHistory(base, consoleSnapshot(c, { method, url, headers, body: hasBody ? c.body : '', bodyMode: c.bodyMode }));
    notify(t('请求失败：{msg}', { msg: c.error }), 'error', 4200);
    return null;
  } finally {
    c.sending = false;
  }
}

export async function fillConsoleFromRule(rule) {
  try {
    const report = await api.validateRule(rule);
    if (!report || !report.valid || !report.sample) {
      const first = report?.errors?.[0] || report?.error || t('规则未通过校验');
      notify(first, 'error', 4800);
      return false;
    }
    const sample = report.sample;
    const split = splitURL(sample.url || '/');
    const c = state.console;
    const mockPath = String(rule?.mock?.path || rule?.local_path || split.path || '/');
    const relPath = mockPath.startsWith('/') ? mockPath : '/' + mockPath;
    const slug = rule?.group_slug || state.groups.find(g => g.id === rule?.group_id)?.slug || '';
    const templatePath = slug ? '/redirect/' + slug + (relPath === '/' ? '/' : relPath) : relPath;
    const names = [];
    const varRe = /\$\{\*?([A-Za-z_][A-Za-z0-9_]*)\}/g;
    let varMatch;
    while ((varMatch = varRe.exec(templatePath))) {
      if (!names.includes(varMatch[1])) names.push(varMatch[1]);
    }
    const exampleOf = (name) => {
      const ex = rule?.examples?.[name];
      if (ex != null && String(ex).trim() !== '') return String(ex);
      const v = (report.variables || []).find(x => x.name === name);
      return String(v?.example ?? '');
    };
    c.templateMode = true;
    c.templateRuleId = rule?.id || '';
    c.templateRuleName = displayName(rule?.name) || t('未命名规则');
    c.templatePath = templatePath;
    c.pathParams = names.map(name => ({ id: uid('p'), name, value: exampleOf(name) }));
    c.method = (sample.method || 'GET').toUpperCase();
    c.path = templatePath;
    c.params = split.params;
    c.headers = headersToRows(sample.headers || {});
    let mode = rule?.mock?.body?.mode || 'none';
    if (!['none', 'json', 'text', 'form'].includes(mode)) mode = sample.body ? (isJSON(sample.body) ? 'json' : 'text') : 'none';
    c.bodyMode = isNoBodyMethod(c.method) ? 'none' : mode;
    c.body = c.bodyMode === 'none' ? '' : (sample.body || '');
    c.tab = c.pathParams.length ? 'path' : (c.bodyMode !== 'none' && c.body ? 'body' : 'params');
    c.response = null;
    c.requestPreview = null;
    c.error = '';
    c.responseTab = 'body';
    navigate('/console');
    return true;
  } catch (e) {
    notify(t('无法生成示例请求：{msg}', { msg: e.message }), 'error', 4500);
    return false;
  }
}

export function openRuleDraftFromConsole() {
  const c = state.console;
  const method = String(c.method || 'GET').toUpperCase();
  const split = splitURL(resolveConsolePath(c) || '/');
  const params = split.params.length ? split.params : c.params;
  const noBody = isNoBodyMethod(method);
  let localBody;
  let upBody;
  if (noBody) {
    localBody = { mode: 'none', template: '' };
    upBody = { mode: 'none', template: '' };
  } else if (c.bodyMode === 'form') {
    const fields = parseFormBody(c.body).map(f => ({ name: f.name, value: f.value, optional: false, match: 'exact' }));
    localBody = { mode: 'form', fields };
    upBody = { mode: 'form', fields: fields.map(f => ({ name: f.name, value: f.value })) };
  } else if (c.bodyMode === 'json' || c.bodyMode === 'text') {
    localBody = { mode: c.bodyMode, template: c.body, strict: false };
    upBody = { mode: c.bodyMode, template: c.body };
  } else {
    localBody = { mode: 'none', template: '' };
    upBody = { mode: 'none', template: '' };
  }
  const query = params.map(p => ({ name: p.name, value: p.value, match: 'exact', optional: false }));
  const headers = rowsToHeaders(c.headers);
  const headerFields = Object.entries(headers).map(([name, value]) => ({ name, value, match: 'exact', optional: false }));
  const draft = {
    name: t('来自调试台的规则'),
    enabled: true,
    priority: 0,
    spec_version: 2,
    group_id: state.rulesGroup || '',
    mode: 'normal',
    mock: {
      method,
      path: split.path || '/',
      query,
      headers: headerFields,
      body: localBody,
      strict_query: false,
    },
    upstream: {
      method,
      base_url: '',
      path: split.path || '/',
      query: query.map(q => ({ name: q.name, value: q.value })),
      headers: [],
      body: upBody,
      pass_query: false,
      query_override: false,
      header_mode: 'all',
    },
    examples: {},
    cache_enabled: true,
    cache_ttl: 0,
    cache_status: [],
    key_parts: [],
    allow_match_only: false,
  };
  state.ruleDraft = draft;
  navigate('/rules/new');
}

export async function clearLogs() {
  const ok = await askConfirm(t('清空全部请求日志？'), { title: t('清空日志'), okText: t('清空') });
  if (!ok) return false;
  try {
    await api.clearLogs();
    notify(t('日志已清空'));
    await Promise.all([loadLogs({ silent: true }), loadStats({ silent: true })]);
    return true;
  } catch (e) {
    notify(t('清空失败：{msg}', { msg: e.message }), 'error');
    return false;
  }
}

export const actions = {
  applyTheme,
  notify,
  askConfirm,
  resolveConfirm,
  copyToClipboard,
  navigate,
  openCacheEntry,
  loadStats,
  loadGroups,
  createGroup,
  updateGroup,
  deleteGroup,
  loadConfig,
  updateConfig,
  clearAdminToken,
  loadSQLiteDBs,
  createCacheDB,
  setDefaultCacheDB,
  deleteCacheDB,
  migrateGroupCache,
  loadMigrationState,
  resumeMigration,
  checkpointWAL,
  loadRules,
  loadEntries,
  loadLogs,
  resetLogFilters,
  refreshAll,
  toggleRule,
  setRuleMode,
  setRuleMockScenario,
  markRuleAsWebSocket,
  exportPack,
  importPack,
  duplicateRule,
  deleteRule,
  flushCache,
  deleteEntry,
  batchDeleteEntries,
  setTheme,
  toggleTheme,
  buildCurl,
  consoleURL,
  resolveConsolePath,
  unlockConsolePath,
  extractConsoleQuery,
  sendConsole,
  fillConsoleFromRule,
  openRuleDraftFromConsole,
  clearHistory,
  restoreHistory,
  clearLogs,
};

export const pageMeta = computed(() => {
  const r = state.route;
  if (r.name === 'rule') {
    const rule = state.rules.find(x => x.id === r.id);
    return {
      title: r.id === 'new' ? t('新建规则') : (displayName(rule?.name) || t('编辑规则')),
      eyebrow: t('规则 / 编辑器'),
    };
  }
  switch (r.name) {
    case 'console': return { title: t('调试台'), eyebrow: t('请求工作台') };
    case 'rules': return { title: t('规则'), eyebrow: t('分组与路由') };
    case 'datasets': return { title: t('数据集'), eyebrow: t('有状态模拟数据') };
    case 'relations': return { title: t('关联关系'), eyebrow: t('规则与数据集') };
    case 'prompts': return { title: t('AI 提示词'), eyebrow: t('场景提示词生成') };
    case 'cache': return { title: t('缓存'), eyebrow: t('响应存储') };
    case 'logs': return { title: t('日志'), eyebrow: t('请求追踪') };
    case 'settings': return { title: t('设置'), eyebrow: t('基础配置与数据存储') };
    case 'help': return { title: t('帮助'), eyebrow: t('使用说明与内置样例') };
    default: return { title: t('概览'), eyebrow: t('运行状态') };
  }
});
