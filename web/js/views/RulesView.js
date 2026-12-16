import { state, actions } from '../store.js';
import { api } from '../api.js';
import { t } from '../i18n.js';
import {
  fmtBytes, truncate, ruleMethod, ruleUpstreamMethod, ruleUpstreamURL, ttlLabel, countVars, fmtRelative,
  modeMeta, ruleEffectivePath, displayName,
} from '../utils.js';

const { computed, reactive, ref, onMounted } = window.Vue;

const MODE_KEYS = ['normal', 'passthrough', 'intercept', 'mock'];

// 新建规则时的起步模板：只填常用默认值，进入编辑器后仍可全改。
const RULE_TEMPLATES = [
  {
    key: 'blank', label: '空白规则', icon: 'file',
    desc: '从零配置本服务与上游请求',
    draft: {},
  },
  {
    key: 'json', label: 'JSON 接口缓存', icon: 'database',
    desc: 'GET /api/items 回源到同一路径，命中后不再回源',
    draft: {
      mock: { method: 'GET', path: '/api/items' },
      upstream: { method: 'GET', base_url: 'http://127.0.0.1:3000', path: '/api/items' },
      mode: 'normal',
      cache_enabled: true,
      cache_ttl: 0,
    },
  },
  {
    key: 'pathvar', label: '带路径变量', icon: 'braces',
    desc: '捕获 /api/user/${id}，转发到上游 /users/${id}',
    draft: {
      mock: { method: 'GET', path: '/api/user/${id}' },
      upstream: { method: 'GET', base_url: 'http://127.0.0.1:3000', path: '/users/${id}' },
      mode: 'normal',
      examples: { id: '42' },
    },
  },
  {
    key: 'post', label: 'POST + JSON', icon: 'arrowRight',
    desc: '接收 JSON 请求体并透传给上游，适合登录/创建接口',
    draft: {
      mock: { method: 'POST', path: '/api/login', body: { mode: 'json', template: '' } },
      upstream: {
        method: 'POST', base_url: 'http://127.0.0.1:3000', path: '/api/login',
        body: { mode: 'passthrough' },
      },
      mode: 'passthrough',
    },
  },
];

function deepClone(v) {
  return JSON.parse(JSON.stringify(v));
}

function blankGroup() {
  return { id: '', name: '', slug: '', description: '', cache_db_id: '', cache_db_name: '' };
}

function slugify(text) {
  return String(text || '')
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 40);
}

function normalizeUpstreamURL(text) {
  const s = String(text || '').trim();
  const m = /^([a-z][a-z0-9+.-]*:\/\/)([^/?#]*)([^?#]*)(?:\?([^#]*))?(?:#.*)?$/i.exec(s);
  if (!m) return s;
  const params = new URLSearchParams(m[4] || '');
  params.sort();
  const qs = params.toString();
  return m[1].toLowerCase() + m[2].toLowerCase() + (m[3] || '/') + (qs ? '?' + qs : '');
}

export default {
  name: 'RulesView',
  setup() {
    const search = ref('');
    const filter = ref('all');
    const pickerOpen = ref(false);
    const pickerGroup = ref('');
    const pickerName = ref('');
    const pickerTemplate = ref('blank');

    const datasets = ref([]);
    const datasetsLoaded = ref(false);
    const datasetBusy = reactive({});

    const duplicateOpen = ref(false);
    const duplicateSrc = ref(null);
    const duplicateName = ref('');
    const duplicateURL = ref('');
    const duplicateError = ref('');
    const duplicateSaving = ref(false);
    const duplicateURLSame = computed(() => {
      const src = duplicateSrc.value;
      if (!src) return false;
      const srcURL = String(ruleUpstreamURL(src) || '').trim();
      if (!srcURL) return false;
      return normalizeUpstreamURL(duplicateURL.value) === normalizeUpstreamURL(srcURL);
    });

    const packOpen = ref(false);
    const packBusy = ref(false);
    const packGroups = ref([]);
    const packSel = reactive({ groups: {}, rules: {} });
    const packExpanded = reactive({});
    const importInput = ref(null);
    const packGroupCount = computed(() => packGroups.value.filter(
      g => packSel.groups[g.id] || g.rules.some(r => packSel.rules[r.id]),
    ).length);
    const packRuleCount = computed(() => packGroups.value.reduce(
      (n, g) => n + g.rules.filter(r => packSel.rules[r.id]).length, 0,
    ));
    const packAllExpanded = computed(() => packGroups.value.length > 0
      && packGroups.value.every(g => g.rules.length && packExpanded[g.id]));

    const groupModalOpen = ref(false);
    const groupModalMode = ref('create');
    const groupForm = reactive(blankGroup());
    const groupError = ref('');
    const groupSaving = ref(false);
    const groupSlugTouched = ref(false);

    const cacheDBOptions = computed(() => (state.sqliteDBs || []).filter(d => d.kind === 'cache'));

    const counts = computed(() => {
      const list = state.rules || [];
      return {
        all: list.length,
        enabled: list.filter(r => r.enabled).length,
        disabled: list.filter(r => !r.enabled).length,
        cached: list.filter(r => r.cache_enabled).length,
        invalid: list.filter(r => r.valid === false).length,
        legacy: list.filter(r => r.legacy).length,
      };
    });

    const filtered = computed(() => {
      const q = search.value.trim().toLowerCase();
      let list = (state.rules || []).slice();
      if (state.rulesGroup) list = list.filter(r => r.group_id === state.rulesGroup);
      if (filter.value === 'enabled') list = list.filter(r => r.enabled);
      else if (filter.value === 'disabled') list = list.filter(r => !r.enabled);
      else if (filter.value === 'cached') list = list.filter(r => r.cache_enabled);
      else if (filter.value === 'invalid') list = list.filter(r => r.valid === false);
      else if (filter.value === 'legacy') list = list.filter(r => r.legacy);
      if (q) {
        list = list.filter(r => {
          const hay = [
            r.name, r.local_path, r.target_url, r.group_name, r.group_slug, r.mode,
            r.mock?.path, r.mock?.method,
            r.upstream?.path, r.upstream?.base_url,
          ].filter(Boolean).join(' ').toLowerCase();
          return hay.includes(q);
        });
      }
      // 同优先级保持服务端顺序，避免编辑（如切换拦截/透传）后规则跳到列表顶部。
      return list.sort((a, b) => (a.priority || 0) - (b.priority || 0));
    });

    function groupOf(rule) {
      if (rule.group_name) return { name: rule.group_name, slug: rule.group_slug };
      return state.groups.find(g => g.id === rule.group_id) || null;
    }
    function groupLabel(rule) {
      const g = groupOf(rule);
      return g ? displayName(g.name) : t('未分组');
    }

    function isWSRule(rule) {
      const ws = rule.ws;
      return !!(ws && (ws.enabled || (ws.groups || []).length || (ws.unsolicited || []).length));
    }
    function wsSummary(rule) {
      const n = ((rule.ws && rule.ws.groups) || []).length;
      if (!isWSRule(rule)) return 'WebSocket';
      return n ? t('WebSocket · {n} 组', { n }) : 'WebSocket';
    }
    function edit(rule) {
      actions.navigate('/rules/' + encodeURIComponent(rule.id));
    }
    async function markWS(rule) {
      if (isWSRule(rule)) {
        edit(rule);
        return;
      }
      await actions.markRuleAsWebSocket(rule);
    }
    async function tryRule(rule) {
      await actions.fillConsoleFromRule(rule);
    }
    async function toggle(rule) {
      await actions.toggleRule(rule);
    }
    async function setMode(rule, mode) {
      await actions.setRuleMode(rule, mode);
    }
    async function remove(rule) {
      if (rule.builtin) {
        actions.notify(t('内置测试样例不允许删除，可在编辑器中停用'), 'info', 3600);
        return;
      }
      await actions.deleteRule(rule);
    }
    async function clearCache(rule) {
      await actions.flushCache(rule.id);
    }
    function selectGroup(g) {
      state.rulesGroup = state.rulesGroup === g.id ? '' : g.id;
    }
    function newRule(g) {
      if (!state.groups.length) {
        actions.notify(t('请先创建规则分组，再新建规则'), 'info', 3600);
        openCreateGroup();
        return;
      }
      pickerGroup.value = (g && g.id) || state.rulesGroup || state.groups[0].id;
      pickerName.value = '';
      pickerTemplate.value = 'blank';
      pickerOpen.value = true;
    }
    function startRuleInGroup(g) {
      newRule(g);
    }
    function selectTemplate(tpl) {
      pickerTemplate.value = tpl.key;
      // 只在用户还没填名称时带上模板名，避免覆盖已输入的内容。
      if (tpl.key !== 'blank' && !pickerName.value.trim()) pickerName.value = t(tpl.label);
    }
    function confirmNewRule() {
      const name = pickerName.value.trim();
      if (!pickerGroup.value || !name) return;
      const tpl = RULE_TEMPLATES.find(t => t.key === pickerTemplate.value) || RULE_TEMPLATES[0];
      state.rulesGroup = pickerGroup.value;
      state.ruleDraft = { ...deepClone(tpl.draft), name, group_id: pickerGroup.value };
      pickerOpen.value = false;
      actions.navigate('/rules/new');
    }
    function resetFilters() {
      search.value = '';
      filter.value = 'all';
      state.rulesGroup = '';
    }

    function openDuplicate(rule) {
      duplicateSrc.value = rule;
      duplicateName.value = t('{name} 副本', { name: displayName(rule.name) || t('规则') });
      duplicateURL.value = ruleUpstreamURL(rule);
      duplicateError.value = '';
      duplicateOpen.value = true;
    }
    function closeDuplicate() {
      duplicateOpen.value = false;
      duplicateSrc.value = null;
      duplicateURL.value = '';
      duplicateError.value = '';
    }
    function duplicateURLProblem() {
      const url = duplicateURL.value.trim();
      // 留空或保持原值表示沿用源规则地址，属于正常复用方式。
      if (!url || duplicateURLSame.value) return '';
      if (!/^https?:\/\/[^/?#\s]+/i.test(url)) {
        return t('请输入完整 URL，需以 http:// 或 https:// 开头并包含主机');
      }
      return '';
    }
    async function confirmDuplicate() {
      const rule = duplicateSrc.value;
      const name = duplicateName.value.trim();
      if (!rule || !name || duplicateSaving.value) return;
      const problem = duplicateURLProblem();
      if (problem) {
        duplicateError.value = problem;
        return;
      }
      duplicateError.value = '';
      duplicateSaving.value = true;
      try {
        // 与源规则相同时不传 upstream_url，后端才允许「原样复制」。
        const target = duplicateURLSame.value ? '' : duplicateURL.value.trim();
        const created = await actions.duplicateRule(rule, name, target);
        if (created) closeDuplicate();
      } finally {
        duplicateSaving.value = false;
      }
    }

    function openCreateGroup() {
      groupModalMode.value = 'create';
      Object.assign(groupForm, blankGroup());
      groupSlugTouched.value = false;
      groupError.value = '';
      groupModalOpen.value = true;
      actions.loadSQLiteDBs({ silent: true });
    }
    function openEditGroup(g) {
      groupModalMode.value = 'edit';
      Object.assign(groupForm, {
        id: g.id, name: g.name, slug: g.slug, description: g.description || '',
        cache_db_id: g.cache_db_id || '', cache_db_name: g.cache_db_name || '',
        _origCacheDbId: g.cache_db_id || '',
      });
      groupSlugTouched.value = true;
      groupError.value = '';
      groupModalOpen.value = true;
      actions.loadSQLiteDBs({ silent: true });
    }
    function closeGroupModal() {
      groupModalOpen.value = false;
      groupError.value = '';
    }
    function onGroupNameInput() {
      if (groupModalMode.value === 'create' && !groupSlugTouched.value) groupForm.slug = slugify(groupForm.name);
    }
    function validateGroup() {
      if (!groupForm.name.trim()) return t('请填写分组名称');
      if (!/^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$/.test(groupForm.slug)) {
        return t('分组标识只能使用小写字母、数字和中划线，长度 1-40');
      }
      return '';
    }
    async function saveGroup() {
      const err = validateGroup();
      if (err) {
        groupError.value = err;
        return;
      }
      groupSaving.value = true;
      try {
        // 编辑且改了绑库：先迁移（带预览与二次确认），成功后再保存名称/标识/描述，避免数据落在旧库读不到。
        const origCacheDbId = groupForm._origCacheDbId || '';
        const nextCacheDbId = groupForm.cache_db_id || '';
        const changingBind = groupModalMode.value === 'edit' && nextCacheDbId !== origCacheDbId;
        if (changingBind && state.migration) {
          groupError.value = t('有未完成的缓存迁移，请先到「设置」页恢复完成，再改绑分组');
          return;
        }
        let migrated = false;
        if (changingBind) {
          const g = state.groups.find(x => x.id === groupForm.id)
            || { id: groupForm.id, name: groupForm.name, cache_db_id: origCacheDbId };
          migrated = await actions.migrateGroupCache(g, nextCacheDbId);
          if (!migrated) {
            groupError.value = t('切换缓存库未完成（已取消或失败），分组未保存；可在「设置」页查看迁移状态并恢复');
            return;
          }
        }
        const payload = {
          name: groupForm.name.trim(), slug: groupForm.slug.trim(), description: groupForm.description.trim(),
          cache_db_id: nextCacheDbId,
        };
        const saved = groupModalMode.value === 'create'
          ? await actions.createGroup(payload)
          : await actions.updateGroup(groupForm.id, payload);
        if (saved) {
          if (groupModalMode.value === 'create') state.rulesGroup = saved.id;
          closeGroupModal();
        } else if (migrated) {
          // 迁移已改绑成功，只是名称/标识没保存：提示不要重复改绑，只改文本后重试。
          groupError.value = t('缓存已迁移并改绑成功，但分组名称/标识未保存；请只修改名称或标识后重新保存（不要再改绑）');
        } else {
          groupError.value = t('保存失败，请检查分组标识是否已被占用');
        }
      } finally {
        groupSaving.value = false;
      }
    }
    async function removeGroup(g) {
      const ok = await actions.deleteGroup(g);
      if (ok && state.rulesGroup === g.id) state.rulesGroup = '';
    }

    function openExport() {
      packGroups.value = (state.groups || []).map(g => ({
        id: g.id,
        name: g.name,
        slug: g.slug,
        rules: (state.rules || []).filter(r => r.group_id === g.id),
      }));
      for (const k of Object.keys(packSel.groups)) delete packSel.groups[k];
      for (const k of Object.keys(packSel.rules)) delete packSel.rules[k];
      for (const k of Object.keys(packExpanded)) delete packExpanded[k];
      for (const g of packGroups.value) {
        packSel.groups[g.id] = true;
        packExpanded[g.id] = false;
        for (const r of g.rules) packSel.rules[r.id] = true;
      }
      packOpen.value = true;
    }
    function closeExport() {
      if (!packBusy.value) packOpen.value = false;
    }
    function packGroupChecked(g) {
      if (!g.rules.length) return !!packSel.groups[g.id];
      return g.rules.every(r => packSel.rules[r.id]);
    }
    function packGroupPartial(g) {
      if (!g.rules.length) return false;
      const picked = g.rules.filter(r => packSel.rules[r.id]).length;
      return picked > 0 && picked < g.rules.length;
    }
    function packGroupPicked(g) {
      return g.rules.filter(r => packSel.rules[r.id]).length;
    }
    function togglePackExpand(g) {
      if (!g.rules.length) return;
      packExpanded[g.id] = !packExpanded[g.id];
    }
    function packExpandAll() {
      const next = !packAllExpanded.value;
      for (const g of packGroups.value) {
        if (g.rules.length) packExpanded[g.id] = next;
      }
    }
    function togglePackGroup(g) {
      const next = !packGroupChecked(g);
      packSel.groups[g.id] = next;
      for (const r of g.rules) packSel.rules[r.id] = next;
    }
    function togglePackRule(g, r) {
      packSel.rules[r.id] = !packSel.rules[r.id];
      packSel.groups[g.id] = g.rules.length ? g.rules.every(x => packSel.rules[x.id]) : packSel.groups[g.id];
    }
    function packSelectAll(on) {
      for (const g of packGroups.value) {
        packSel.groups[g.id] = on;
        for (const r of g.rules) packSel.rules[r.id] = on;
      }
    }
    async function confirmExport() {
      if (packBusy.value) return;
      const groupIds = [];
      const ruleIds = [];
      for (const g of packGroups.value) {
        const picked = g.rules.filter(r => packSel.rules[r.id]);
        if (packSel.groups[g.id] || picked.length) groupIds.push(g.id);
        for (const r of picked) ruleIds.push(r.id);
      }
      if (!groupIds.length && !ruleIds.length) {
        actions.notify(t('请至少选择一个分组或规则'), 'error');
        return;
      }
      packBusy.value = true;
      try {
        const ok = await actions.exportPack({ group_ids: groupIds, rule_ids: ruleIds });
        if (ok) packOpen.value = false;
      } finally {
        packBusy.value = false;
      }
    }
    function triggerImport() {
      if (!packBusy.value) importInput.value?.click();
    }
    async function onImportFile(e) {
      const file = e.target.files && e.target.files[0];
      e.target.value = '';
      if (!file) return;
      packBusy.value = true;
      try {
        await actions.importPack(file);
      } finally {
        packBusy.value = false;
      }
    }

    function datasetOpLabel(op) {
      const map = {
        list: t('list 列表'), get: t('get 详情'), create: t('create 创建'), update: t('update 更新'),
        patch: t('patch 局部更新'), delete: t('delete 删除'), batch_delete: t('batch_delete 批量删除'),
      };
      return map[op] || op || '—';
    }

    function datasetInfo(r) {
      return (r.mock_response && r.mock_response.dataset) || null;
    }

    async function loadDatasets() {
      try {
        const list = await api.datasets();
        datasets.value = Array.isArray(list) ? list : [];
      } catch {
        datasets.value = [];
      } finally {
        datasetsLoaded.value = true;
      }
    }

    function findDatasetForRule(name, groupId) {
      const list = datasets.value || [];
      const own = list.find(d => d.name === name && (d.group_id || '') === (groupId || ''));
      if (own) return own;
      if (!groupId) return null;
      // 运行时找不到同分组数据集时会回退到未分组的全局数据集。
      return list.find(d => d.name === name && !d.group_id) || null;
    }

    function datasetMissing(r) {
      if (!datasetsLoaded.value) return false;
      const d = datasetInfo(r);
      if (!d || !String(d.name || '').trim()) return false;
      return !findDatasetForRule(String(d.name).trim(), r.group_id);
    }

    async function recreateDataset(r) {
      const d = datasetInfo(r);
      if (!d || !String(d.name || '').trim()) return;
      const ok = await actions.askConfirm(
        t('数据集「{name}」当前不存在。按规则所属分组重建一个空数据集（主键 id，种子模板 []）？字段规则、约定等高级配置需之后再通过 AI 或数据集配置补全。', { name: d.name }),
        { title: t('按规则重建数据集'), okText: t('重建') },
      );
      if (!ok) return;
      datasetBusy[r.id] = true;
      try {
        await api.createDataset({ group_id: r.group_id || '', name: d.name, id_field: 'id', seed_template: [] });
        actions.notify(t('数据集「{name}」已重建', { name: d.name }), 'success');
        await Promise.all([loadDatasets(), actions.loadRules({ silent: true })]);
      } catch (e) {
        actions.notify(t('重建失败：{msg}', { msg: e.message }), 'error', 4800);
      } finally {
        datasetBusy[r.id] = false;
      }
    }

    function prefixOf(g) {
      return '/redirect/' + g.slug;
    }

    onMounted(() => {
      actions.loadRules({ silent: false });
      loadDatasets();
      if (!state.groupsLoaded) actions.loadGroups({ silent: true });
    });

    return {
      state, actions, search, filter, counts, filtered, pickerOpen, pickerGroup, pickerName,
      groupOf, groupLabel, edit, tryRule, toggle, setMode, remove, clearCache, newRule, confirmNewRule,
      isWSRule, wsSummary, markWS,
      startRuleInGroup, selectGroup, resetFilters, MODE_KEYS,
      duplicateOpen, duplicateSrc, duplicateName, duplicateURL, duplicateError, duplicateURLSame,
      duplicateSaving, openDuplicate, closeDuplicate, confirmDuplicate,
      RULE_TEMPLATES, pickerTemplate, selectTemplate,
      packOpen, packBusy, packGroups, packSel, packExpanded, importInput, packGroupCount, packRuleCount,
      packAllExpanded, openExport, closeExport, packGroupChecked, packGroupPartial, packGroupPicked,
      togglePackExpand, packExpandAll, togglePackGroup, togglePackRule, packSelectAll,
      confirmExport, triggerImport, onImportFile,
      groupModalOpen, groupModalMode, groupForm, groupError, groupSaving, cacheDBOptions,
      openCreateGroup, openEditGroup, closeGroupModal, onGroupNameInput, saveGroup, removeGroup, prefixOf,
      fmtBytes, truncate, ruleMethod, ruleUpstreamMethod, ruleUpstreamURL, ttlLabel, countVars, fmtRelative,
      modeMeta, ruleEffectivePath, datasetOpLabel, datasetInfo,
      datasetMissing, recreateDataset, datasetBusy,
    };
  },
  template: `
  <div class="view rules-view scroll-view">
    <header class="view-head">
      <div>
        <span class="eyebrow">{{ $t('分组与路由') }}</span>
        <h2>{{ $t('规则') }}</h2>
        <p>{{ $t('规则归属于分组，入口为') }} <code class="mono">{{ $t('/redirect/{分组}/{规则路径}') }}</code>{{ $t('。在这里管理分组、规则与缓存策略。') }}</p>
      </div>
      <div class="view-actions">
        <button class="btn" @click="actions.loadRules({ silent: false })"><icon name="refresh" :size="16" :class="{ spin: state.rulesLoading }"/>{{ $t('刷新') }}</button>
        <button class="btn" @click="openExport" :disabled="packBusy"><icon name="download" :size="16"/>{{ $t('导出') }}</button>
        <button class="btn" @click="triggerImport" :disabled="packBusy"><icon name="upload" :size="16"/>{{ packBusy ? $t('处理中…') : $t('导入') }}</button>
        <input ref="importInput" type="file" class="hidden-file" accept=".pack,application/json,application/octet-stream" @change="onImportFile">
        <button class="btn" @click="openCreateGroup"><icon name="layers" :size="16"/>{{ $t('新建分组') }}</button>
        <button class="btn btn-primary" @click="newRule()"><icon name="plus" :size="16"/>{{ $t('新建规则') }}</button>
      </div>
    </header>

    <section class="group-board card">
      <header class="group-board-head">
        <div>
          <span class="eyebrow">{{ $t('入口组织') }}</span>
          <h3>{{ $t('分组') }}</h3>
          <p class="muted small">{{ $t('点击分组可筛选其下的规则；每条规则都必须归属一个分组。') }}</p>
        </div>
        <span class="muted small">{{ $t('{groups} 个分组 · {rules} 条规则', { groups: state.groups.length, rules: counts.all }) }}</span>
      </header>
      <div v-if="state.groupsError" class="alert alert-error"><icon name="alert" :size="16"/><span>{{ state.groupsError }}</span></div>
      <div v-if="!state.groups.length" class="pane-empty">
        <span>{{ $t('还没有分组。创建第一个分组后即可新建规则。') }}</span>
        <button class="btn btn-sm btn-primary" @click="openCreateGroup"><icon name="plus" :size="14"/>{{ $t('创建分组') }}</button>
      </div>
      <div v-else class="group-strip">
        <button type="button" class="group-tile group-tile-all" :class="{ active: !state.rulesGroup }" @click="state.rulesGroup = ''">
          <span class="group-tile-copy"><strong>{{ $t('全部分组') }}</strong><code class="mono">/redirect/*</code></span>
          <span class="badge badge-muted">{{ counts.all }}</span>
        </button>
        <article v-for="g in state.groups" :key="g.id" class="group-tile" :class="{ active: state.rulesGroup === g.id }">
          <button type="button" class="group-tile-main" @click="selectGroup(g)" :title="$t('筛选 {name}', { name: $name(g.name) })">
            <span class="group-tile-avatar">{{ ($name(g.name) || g.slug || '?').slice(0, 1).toUpperCase() }}</span>
            <span class="group-tile-copy">
              <strong>{{ $name(g.name) }}</strong>
              <code class="mono" :title="prefixOf(g)">{{ prefixOf(g) }}</code>
            </span>
            <span class="badge badge-muted">{{ g.rule_count || 0 }}</span>
          </button>
          <div class="group-tile-actions">
            <button type="button" :title="$t('在此分组新建规则')" @click="startRuleInGroup(g)"><icon name="plus" :size="14"/></button>
            <button type="button" :title="$t('编辑分组')" @click="openEditGroup(g)"><icon name="edit" :size="14"/></button>
            <button type="button" :title="$t('删除分组（需先移走规则）')" @click="removeGroup(g)" :disabled="g.rule_count > 0"><icon name="trash" :size="14"/></button>
          </div>
        </article>
      </div>
    </section>

    <div class="filter-bar card">
      <div class="search-box">
        <icon name="search" :size="16"/>
        <input v-model="search" class="search-input" :placeholder="$t('搜索名称、路径、上游地址…')">
        <button v-if="search" class="search-clear" @click="search = ''" :title="$t('清空')"><icon name="close" :size="13"/></button>
      </div>
      <select v-model="state.rulesGroup" class="select select-sm">
        <option value="">{{ $t('全部分组') }}</option>
        <option v-for="g in state.groups" :key="g.id" :value="g.id">{{ $name(g.name) }}{{ $t('（/{slug}）', { slug: g.slug }) }}</option>
      </select>
      <div class="filter-pills">
        <button :class="{ active: filter === 'all' }" @click="filter = 'all'">{{ $t('全部') }} <span>{{ counts.all }}</span></button>
        <button :class="{ active: filter === 'enabled' }" @click="filter = 'enabled'">{{ $t('启用') }} <span>{{ counts.enabled }}</span></button>
        <button :class="{ active: filter === 'disabled' }" @click="filter = 'disabled'">{{ $t('停用') }} <span>{{ counts.disabled }}</span></button>
        <button :class="{ active: filter === 'cached' }" @click="filter = 'cached'">{{ $t('缓存') }} <span>{{ counts.cached }}</span></button>
        <button v-if="counts.invalid" :class="{ active: filter === 'invalid' }" @click="filter = 'invalid'">{{ $t('需修复') }} <span>{{ counts.invalid }}</span></button>
        <button v-if="counts.legacy" :class="{ active: filter === 'legacy' }" @click="filter = 'legacy'">{{ $t('旧格式') }} <span>{{ counts.legacy }}</span></button>
      </div>
      <span class="muted small filter-count">{{ $t('{n} 条', { n: filtered.length }) }}</span>
    </div>

    <div class="scroll-region">
    <div class="notice notice-info">
      <icon name="braces" :size="17"/>
      <div>
        <strong>{{ $t('变量语法：') }}<code>{{ $t('\${变量名}') }}</code> · {{ $t('入口统一走') }} <code>/redirect/</code></strong>
        <span>{{ $t('本服务侧负责捕获，上游侧负责使用。每个上游变量都必须能在本服务侧找到唯一来源；仅用于匹配的变量请开启“仅匹配变量”。') }}</span>
      </div>
    </div>

    <div v-if="state.rulesError" class="alert alert-error">
      <icon name="alert" :size="17"/><span>{{ state.rulesError }}</span>
    </div>

    <loading-block v-if="state.rulesLoading && !state.rules.length" :rows="4"/>

    <div v-else-if="!filtered.length" class="card empty-card">
      <empty-state v-if="!state.rules.length" icon="rules" :title="$t('还没有规则')" :description="$t('规则把本地路径映射到上游地址，并决定缓存策略。新建时可以选一个现成模板，不用从空白开始。')">
        <button class="btn btn-primary" @click="newRule()"><icon name="plus" :size="16"/>{{ $t('新建规则') }}</button>
        <button class="btn" @click="actions.navigate('/help')"><icon name="book" :size="16"/>{{ $t('查看帮助与内置示例') }}</button>
      </empty-state>
      <empty-state v-else icon="search" :title="$t('没有匹配的规则')" :description="$t('换一个关键词，或清空筛选条件。')">
        <button class="btn" @click="resetFilters">{{ $t('清空筛选') }}</button>
      </empty-state>
    </div>

    <div v-else class="rule-list">
      <article v-for="r in filtered" :key="r.id" class="rule-card card" :class="{ disabled: !r.enabled }">
        <div class="rule-left">
          <label class="switch" :class="{ on: r.enabled }" :title="r.enabled ? $t('停用规则') : $t('启用规则')">
            <input type="checkbox" :checked="r.enabled" @change="toggle(r)">
            <span></span>
          </label>
        </div>
        <div class="rule-main">
          <div class="rule-title-row">
            <h3>{{ $name(r.name) }}</h3>
            <span v-if="r.builtin" class="badge badge-info" :title="$t('内置测试样例：不允许删除，可停用或修改参数')"><icon name="shield" :size="12"/>{{ $t('内置') }}</span>
            <span class="group-chip" :title="$t('入口 /redirect/{slug}', { slug: r.group_slug || '' })">
              <icon name="layers" :size="12"/>{{ groupLabel(r) }}
              <code v-if="r.group_slug" class="mono">/{{ r.group_slug }}</code>
            </span>
            <div class="mode-switch" role="group" :aria-label="$t('运行模式')">
              <button v-for="m in MODE_KEYS" :key="m" type="button"
                class="mode-option" :class="['mode-' + m, { active: (r.mode || 'normal') === m }]"
                :aria-pressed="(r.mode || 'normal') === m" :title="modeMeta(m).desc"
                @click="setMode(r, m)">
                {{ modeMeta(m).label }}
              </button>
            </div>
            <span v-if="r.legacy" class="badge badge-amber" :title="$t('旧格式规则会保留兼容字段')">{{ $t('旧格式') }}</span>
            <span v-if="r.priority" class="badge badge-muted">{{ $t('优先级 {n}', { n: r.priority }) }}</span>
            <span v-if="r.cache_enabled" class="badge badge-green"><icon name="database" :size="12"/>{{ $t('缓存 · {ttl}', { ttl: ttlLabel(r.cache_ttl) }) }}</span>
            <span v-else class="badge badge-muted">{{ $t('不缓存') }}</span>
            <button type="button" class="ws-chip" :class="{ on: isWSRule(r) }"
              :title="isWSRule(r) ? $t('这是一条 WebSocket 规则，点击编辑对话组') : $t('点击标记为 WebSocket：自动改用透传并录制对话组')"
              @click="markWS(r)">
              <icon name="zap" :size="12"/>{{ wsSummary(r) }}
            </button>
            <span v-if="datasetMissing(r)" class="badge badge-red" :title="$t('规则绑定的数据集不存在，请求时会返回 DATASET_NOT_FOUND')">
              <icon name="alert" :size="12"/>{{ $t('数据集缺失') }}
            </span>
            <span v-if="r.valid === false" class="badge badge-red" :title="$summary(r.validation_summary) || $t('规则校验未通过')">
              <icon name="xCircle" :size="12"/>{{ $t('{n} 个错误', { n: r.validation_errors || 0 }) }}
            </span>
            <span v-else-if="r.validation_warnings" class="badge badge-amber" :title="$summary(r.validation_summary) || $t('存在校验警告')">
              <icon name="alert" :size="12"/>{{ $t('{n} 个警告', { n: r.validation_warnings }) }}
            </span>
          </div>

          <div class="route-row">
            <span class="route-side">
              <method-badge :method="ruleMethod(r)"/>
              <code class="mono" :title="ruleEffectivePath(r)">{{ truncate(ruleEffectivePath(r), 42) }}</code>
            </span>
            <span class="route-arrow"><icon name="arrowRight" :size="15"/></span>
            <span v-if="(r.mode || 'normal') === 'intercept'" class="route-side intercept-side">
              <icon name="database" :size="14"/>
              <span>{{ $t('仅读缓存 · 未命中返回默认响应') }}</span>
            </span>
            <span v-else-if="(r.mode || 'normal') === 'mock'" class="route-side intercept-side">
              <icon name="zap" :size="14"/>
              <span v-if="r.mock_response?.dataset">{{ $t('数据集 CRUD · {name} ({op})', { name: r.mock_response.dataset.name, op: r.mock_response.dataset.op }) }}</span>
              <span v-else>{{ r.cache_enabled ? $t('本地模板模拟 · 落盘缓存') : $t('本地模板模拟 · 实时生成') }}</span>
              <select v-if="r.mock_response?.scenarios?.length"
                class="input"
                style="height:24px;padding:0 6px;font-size:12px;width:auto;margin-left:6px"
                :value="r.mock_response.active_scenario || ''"
                :title="$t('切换当前生效的模拟场景')"
                @change="actions.setRuleMockScenario(r, $event.target.value)">
                <option value="">{{ $t('默认响应 ({status})', { status: r.mock_response.status || 200 }) }}</option>
                <option v-for="sc in r.mock_response.scenarios" :key="sc.id" :value="sc.id">
                  {{ sc.name || sc.id }} ({{ sc.status || 200 }})
                </option>
              </select>
            </span>
            <span v-else class="route-side upstream">
              <method-badge :method="ruleUpstreamMethod(r)"/>
              <code class="mono" :title="ruleUpstreamURL(r)">{{ truncate(ruleUpstreamURL(r), 64) }}</code>
            </span>
          </div>

          <div v-if="(r.mode || 'normal') === 'mock' && r.mock_response?.dataset || (r.mode || 'normal') === 'mock' && r.mock_response?.scenarios?.length" class="rule-meta-row" style="flex-wrap:wrap;gap:6px;margin-top:6px">
            <template v-if="r.mock_response?.dataset">
              <span class="badge badge-info"><icon name="database" :size="12"/>{{ $t('数据集 {name}', { name: r.mock_response.dataset.name }) }}</span>
              <span class="badge badge-muted">{{ $t('操作 {op}', { op: datasetOpLabel(r.mock_response.dataset.op) }) }}</span>
              <span class="badge badge-muted">{{ $t('信封 {name}', { name: r.mock_response.dataset.envelope || 'data' }) }}</span>
              <span class="badge badge-muted">{{ $t('主键参数 {name}', { name: r.mock_response.dataset.id_param || 'id' }) }}</span>
              <span v-if="r.mock_response.dataset.default_size" class="badge badge-muted">{{ $t('默认每页 {n}', { n: r.mock_response.dataset.default_size }) }}</span>
              <span v-if="r.mock_response.dataset.filter_fields?.length" class="badge badge-muted">{{ $t('可过滤 {fields}', { fields: r.mock_response.dataset.filter_fields.join(', ') }) }}</span>
              <button v-if="datasetMissing(r)" type="button" class="btn btn-sm" :disabled="datasetBusy[r.id]" @click="recreateDataset(r)">
                <icon name="plus" :size="13"/>{{ datasetBusy[r.id] ? $t('重建中…') : $t('按规则重建数据集') }}
              </button>
              <button type="button" class="btn btn-ghost btn-sm" @click="actions.navigate('/datasets')"><icon name="eye" :size="13"/>{{ $t('查看数据集配置与数据') }}</button>
            </template>
            <span v-if="r.mock_response?.scenarios?.length" class="badge badge-muted">{{ $t('命名场景 {n} 个（{list}）', { n: r.mock_response.scenarios.length, list: r.mock_response.scenarios.map(s => s.id + '→' + (s.status || 200)).join($t('，')) }) }}</span>
          </div>

          <div class="rule-meta-row">
            <span><icon name="braces" :size="13"/>{{ $t('{n} 变量', { n: r.var_count ?? countVars(r) }) }}</span>
            <span><icon name="database" :size="13"/>{{ $t('{n} 条缓存', { n: r.entry_count || 0 }) }}</span>
            <span><icon name="layers" :size="13"/>{{ fmtBytes(r.total_size) }}</span>
            <span v-if="r.spec_warning" class="meta-warn" :title="r.spec_warning"><icon name="alert" :size="13"/>{{ $t('配置警告') }}</span>
            <span class="meta-updated">{{ $t('更新于 {time}', { time: fmtRelative(r.updated_at) }) }}</span>
          </div>
          <div v-if="r.spec_warning" class="rule-warning">{{ r.spec_warning }}</div>
        </div>

        <div class="rule-actions">
          <button class="btn btn-sm" @click="tryRule(r)" :disabled="r.legacy && !r.mock"><icon name="play" :size="14"/>{{ $t('试用') }}</button>
          <button class="btn btn-sm" @click="edit(r)" :disabled="r.legacy && !r.mock"><icon name="edit" :size="14"/>{{ $t('编辑') }}</button>
          <button class="btn btn-ghost btn-icon btn-sm" :title="$t('复制规则')" @click="openDuplicate(r)"><icon name="copy" :size="15"/></button>
          <button class="btn btn-ghost btn-icon btn-sm" :title="$t('清空该规则缓存')" @click="clearCache(r)" :disabled="!r.entry_count"><icon name="trash" :size="15"/></button>
          <button v-if="!r.builtin" class="btn btn-ghost btn-icon btn-sm danger-hover" :title="$t('删除规则')" @click="remove(r)"><icon name="close" :size="15"/></button>
          <span v-else class="builtin-lock" :title="$t('内置测试样例不允许删除')"><icon name="shield" :size="15"/></span>
        </div>
      </article>
    </div>
    </div>

    <teleport to="body">
      <div v-if="groupModalOpen" class="modal-backdrop" @click.self="closeGroupModal">
        <div class="modal-panel card" role="dialog" aria-modal="true">
          <header class="modal-panel-head">
            <div>
              <span class="eyebrow">{{ $t('规则入口') }}</span>
              <h3>{{ groupModalMode === 'create' ? $t('新建分组') : $t('编辑分组') }}</h3>
            </div>
            <button class="btn btn-ghost btn-icon" @click="closeGroupModal" :title="$t('关闭')"><icon name="close" :size="16"/></button>
          </header>
          <div class="modal-panel-body">
            <label class="field">
              <span>{{ $t('分组名称') }}</span>
              <input v-model="groupForm.name" class="input" :placeholder="$t('例如：重庆项目')" @input="onGroupNameInput">
            </label>
            <label class="field">
              <span>{{ $t('分组标识') }} <em>{{ $t('用于 /redirect/{标识}') }}</em></span>
              <input v-model="groupForm.slug" class="input mono" :placeholder="$t('例如：chongqing')" spellcheck="false"
                @input="groupSlugTouched = true">
              <small class="field-hint">{{ $t('小写字母、数字和中划线，长度 1-40；创建后可修改，旧入口随即失效。') }}</small>
            </label>
            <label class="field">
              <span>{{ $t('描述') }} <em>{{ $t('可选') }}</em></span>
              <textarea v-model="groupForm.description" class="input" rows="3" :placeholder="$t('这个分组下的规则用于…')"></textarea>
            </label>
            <label class="field">
              <span>{{ $t('缓存库') }} <em>{{ $t('整组统一使用一个 SQLite；留空用默认库') }}</em></span>
              <select v-model="groupForm.cache_db_id" class="input" :disabled="!!state.migration">
                <option value="">{{ $t('默认缓存库') }}</option>
                <option v-for="d in cacheDBOptions" :key="d.id" :value="d.id">{{ $name(d.name) }}{{ d.is_default ? $t('（默认）') : '' }} — {{ d.path }}</option>
              </select>
              <small class="field-hint">{{ $t('编辑时改绑会先预览并确认，再整组迁移缓存；新建分组可直接选库。库可在「设置」页新建（任意磁盘路径）。') }}</small>
              <small v-if="state.migration" class="field-hint">{{ $t('有未完成的迁移，改绑已暂时禁用：请先到「设置」页恢复完成。') }}</small>
            </label>
            <div class="group-path-preview">
              <span class="muted tiny">{{ $t('示例入口') }}</span>
              <code class="mono">/redirect/{{ groupForm.slug || $t('分组标识') }}/api/user</code>
            </div>
            <div v-if="groupError" class="alert alert-error"><icon name="alert" :size="16"/><span>{{ groupError }}</span></div>
          </div>
          <footer class="modal-panel-foot">
            <button class="btn" @click="closeGroupModal">{{ $t('取消') }}</button>
            <button class="btn btn-primary" :disabled="groupSaving" @click="saveGroup">
              <icon name="check" :size="15"/>{{ groupSaving ? $t('保存中…') : $t('保存') }}
            </button>
          </footer>
        </div>
      </div>

      <div v-if="packOpen" class="modal-backdrop" @click.self="closeExport">
        <div class="modal-panel pack-panel card" role="dialog" aria-modal="true">
          <header class="modal-panel-head">
            <div>
              <span class="eyebrow">{{ $t('数据迁移') }}</span>
              <h3>{{ $t('导出 redirect.pack') }}</h3>
            </div>
            <button class="btn btn-ghost btn-icon" @click="closeExport" :title="$t('关闭')"><icon name="close" :size="16"/></button>
          </header>
          <div class="modal-panel-body">
            <p class="muted small">{{ $t('默认全选所有分组与规则；导出内容包含规则配置、缓存响应体、SSE 间隔与缓存版本副本。') }}</p>
            <div class="pack-toolbar">
              <button class="btn btn-sm" @click="packSelectAll(true)">{{ $t('全选') }}</button>
              <button class="btn btn-sm" @click="packSelectAll(false)">{{ $t('清空') }}</button>
              <button class="btn btn-sm" @click="packExpandAll">
                <icon :name="packAllExpanded ? 'chevronUp' : 'chevronDown'" :size="13"/>
                {{ packAllExpanded ? $t('折叠全部') : $t('展开全部') }}
              </button>
              <span class="pack-summary">{{ $t('已选') }} <strong>{{ packGroupCount }}</strong> {{ $t('个分组 ·') }} <strong>{{ packRuleCount }}</strong> {{ $t('条规则') }}</span>
            </div>
            <div class="pack-tree">
              <div v-for="g in packGroups" :key="g.id" class="pack-group" :class="{ open: packExpanded[g.id] }">
                <div class="pack-group-head">
                  <button type="button" class="pack-toggle" :class="{ open: packExpanded[g.id] }"
                    :disabled="!g.rules.length" @click="togglePackExpand(g)" :title="$t('展开 / 折叠')">
                    <icon name="chevronRight" :size="14"/>
                  </button>
                  <label class="pack-check" :title="$t('选择该分组')">
                    <input type="checkbox" :checked="packGroupChecked(g)" :indeterminate="packGroupPartial(g)"
                      @change="togglePackGroup(g)">
                  </label>
                  <button type="button" class="pack-group-title" :disabled="!g.rules.length" @click="togglePackExpand(g)">
                    <strong>{{ $name(g.name) }}</strong>
                    <code class="mono">/{{ g.slug }}</code>
                  </button>
                  <span class="pack-count">{{ g.rules.length ? packGroupPicked(g) + '/' + g.rules.length : $t('空分组') }}</span>
                </div>
                <div v-if="g.rules.length && packExpanded[g.id]" class="pack-rules">
                  <label v-for="r in g.rules" :key="r.id" class="pack-rule">
                    <input type="checkbox" :checked="!!packSel.rules[r.id]" @change="togglePackRule(g, r)">
                    <span class="pack-rule-name">{{ $name(r.name) }}</span>
                    <code v-if="r.local_path" class="mono pack-rule-path">{{ r.local_path }}</code>
                    <span class="pack-rule-cache" :class="{ empty: !r.entry_count }">
                      {{ r.entry_count ? $t('{n} 条缓存', { n: r.entry_count }) : $t('无缓存') }}
                    </span>
                  </label>
                </div>
              </div>
              <p v-if="!packGroups.length" class="muted small">{{ $t('还没有分组可导出。') }}</p>
            </div>
          </div>
          <footer class="modal-panel-foot">
            <button class="btn" @click="closeExport" :disabled="packBusy">{{ $t('取消') }}</button>
            <button class="btn btn-primary" :disabled="packBusy || (!packGroupCount && !packRuleCount)" @click="confirmExport">
              <icon :name="packBusy ? 'refresh' : 'download'" :size="15" :class="{ spin: packBusy }"/>
              {{ packBusy ? $t('打包中…') : $t('导出 redirect.pack') }}
            </button>
          </footer>
        </div>
      </div>

      <div v-if="duplicateOpen" class="modal-backdrop" @click.self="closeDuplicate">
        <div class="modal-panel card" role="dialog" aria-modal="true">
          <header class="modal-panel-head">
            <div>
              <span class="eyebrow">{{ $t('复制规则') }}</span>
              <h3>{{ $t('创建规则副本') }}</h3>
            </div>
            <button class="btn btn-ghost btn-icon" @click="closeDuplicate" :title="$t('关闭')"><icon name="close" :size="16"/></button>
          </header>
          <div class="modal-panel-body">
            <p class="muted small">{{ $t('保留原规则的全部分组、路径、变量与缓存策略；缓存条目不会复制。') }}</p>
            <label class="field">
              <span>{{ $t('副本名称') }}</span>
              <input v-model="duplicateName" class="input" maxlength="80" spellcheck="false"
                :placeholder="$t('例如：用户详情接口 副本')" autofocus @keyup.enter="confirmDuplicate">
            </label>
            <label class="field">
              <span>{{ $t('副本上游 URL') }} <em>{{ $t('可留空沿用') }}</em></span>
              <input v-model="duplicateURL" class="input mono" spellcheck="false"
                :placeholder="$t('留空则沿用源规则的上游地址')" @input="duplicateError = ''">
              <p v-if="duplicateURLSame" class="field-hint">
                {{ $t('保持原样：副本沿用源规则的上游地址，适合换个分组或改名做对照。') }}<button class="link-btn" @click="duplicateURL = ''">{{ $t('清空') }}</button>
              </p>
              <p v-else class="field-hint">{{ $t('会覆盖副本的上游主机、路径与 Query，mock 匹配路径保持不变。') }}</p>
            </label>
            <div v-if="duplicateError" class="alert alert-error"><icon name="alert" :size="16"/><span>{{ duplicateError }}</span></div>
            <div v-if="duplicateSrc" class="group-path-preview">
              <span class="muted tiny">{{ $t('规则入口') }}</span>
              <code class="mono">{{ ruleEffectivePath(duplicateSrc) }}</code>
            </div>
          </div>
          <footer class="modal-panel-foot">
            <button class="btn" @click="closeDuplicate">{{ $t('取消') }}</button>
            <button class="btn btn-primary" :disabled="duplicateSaving || !duplicateName.trim()" @click="confirmDuplicate">
              <icon :name="duplicateSaving ? 'refresh' : 'copy'" :size="15" :class="{ spin: duplicateSaving }"/>
              {{ duplicateSaving ? $t('复制中…') : $t('创建副本') }}
            </button>
          </footer>
        </div>
      </div>

      <div v-if="pickerOpen" class="modal-backdrop" @click.self="pickerOpen = false">
        <div class="modal-panel card" role="dialog" aria-modal="true">
          <header class="modal-panel-head">
            <div>
              <span class="eyebrow">{{ $t('新建规则') }}</span>
              <h3>{{ $t('命名并选择分组') }}</h3>
            </div>
            <button class="btn btn-ghost btn-icon" @click="pickerOpen = false" :title="$t('关闭')"><icon name="close" :size="16"/></button>
          </header>
          <div class="modal-panel-body">
            <div class="template-block">
              <div class="template-head">
                <strong>{{ $t('从模板开始') }} <em>{{ $t('可选') }}</em></strong>
                <span class="muted small">{{ $t('模板只填常用默认值，进入编辑器后都能改') }}</span>
              </div>
              <div class="template-grid">
                <button v-for="tpl in RULE_TEMPLATES" :key="tpl.key" type="button" class="template-card"
                  :class="{ active: pickerTemplate === tpl.key }" @click="selectTemplate(tpl)">
                  <span class="template-icon"><icon :name="tpl.icon" :size="16"/></span>
                  <span class="template-copy">
                    <strong>{{ $t(tpl.label) }}</strong>
                    <small>{{ $t(tpl.desc) }}</small>
                  </span>
                  <span v-if="pickerTemplate === tpl.key" class="template-check"><icon name="check" :size="13"/></span>
                </button>
              </div>
            </div>
            <label class="field">
              <span>{{ $t('规则名称') }}</span>
              <input v-model="pickerName" class="input" maxlength="80" :placeholder="$t('例如：用户详情接口')" autofocus
                spellcheck="false" @keyup.enter="confirmNewRule">
            </label>
            <p class="muted small">{{ $t('一条规则同时描述两件事：') }}<strong>{{ $t('本服务请求') }}</strong>{{ $t('（客户端如何调用）与') }}<strong>{{ $t('上游请求') }}</strong>{{ $t('（服务如何转发），两侧用') }} <code class="mono">{{ $t('\${变量名}') }}</code> {{ $t('关联。规则入口为') }} <code class="mono">{{ $t('/redirect/{所选分组标识}/{规则路径}') }}</code>{{ $t('。') }}</p>
            <div class="picker-list">
              <label v-for="g in state.groups" :key="g.id" class="picker-item" :class="{ active: pickerGroup === g.id }">
                <input type="radio" name="rule-group" :value="g.id" v-model="pickerGroup">
                <span class="picker-icon"><icon name="layers" :size="16"/></span>
                <span class="picker-copy">
                  <strong>{{ $name(g.name) }}</strong>
                  <code class="mono">/redirect/{{ g.slug }}/…</code>
                </span>
                <span class="badge badge-muted">{{ $t('{n} 条', { n: g.rule_count || 0 }) }}</span>
              </label>
            </div>
            <button class="add-row" @click="pickerOpen = false; openCreateGroup()">
              <icon name="plus" :size="14"/>{{ $t('管理或新建分组') }}
            </button>
          </div>
          <footer class="modal-panel-foot">
            <button class="btn" @click="pickerOpen = false">{{ $t('取消') }}</button>
            <button class="btn btn-primary" :disabled="!pickerGroup || !pickerName.trim()" @click="confirmNewRule">
              <icon name="arrowRight" :size="15"/>{{ $t('进入编辑器') }}
            </button>
          </footer>
        </div>
      </div>
    </teleport>
  </div>`,
};
