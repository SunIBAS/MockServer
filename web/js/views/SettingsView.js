import { state, actions } from '../store.js';
import { t } from '../i18n.js';
import { fmtBytes, displayName } from '../utils.js';

const { computed, onMounted, reactive, ref } = window.Vue;

export default {
  name: 'SettingsView',
  setup() {
    const form = reactive({
      addr: '',
      maxBodyMB: 32,
      upstreamTimeoutSec: 30,
      adminToken: '',
      clearToken: false,
    });
    const tokenInput = ref('');
    const saving = ref(false);
    const cfgError = ref('');
    const newName = ref('');
    const newPath = ref('');
    const creating = ref(false);
    const dbError = ref('');
    const migrating = ref(false);
    const checking = ref(false);

    const cfg = computed(() => state.runtimeConfig);
    const cacheDBs = computed(() => (state.sqliteDBs || []).filter(d => d.kind === 'cache'));
    const systemDB = computed(() => (state.sqliteDBs || []).find(d => d.kind === 'system') || null);
    const groupsByDB = computed(() => {
      const map = {};
      for (const g of state.groups || []) {
        const key = g.cache_db_id || '__default__';
        (map[key] = map[key] || []).push(g);
      }
      return map;
    });

    async function refresh() {
      await Promise.all([
        actions.loadConfig({ silent: true }),
        actions.loadSQLiteDBs({ silent: true }),
        actions.loadGroups({ silent: true }),
      ]);
      if (state.runtimeConfig) {
        form.addr = state.runtimeConfig.addr || '';
        form.maxBodyMB = state.runtimeConfig.max_body_mb || 32;
        form.upstreamTimeoutSec = state.runtimeConfig.upstream_timeout_sec || 30;
      }
    }

    async function saveConfig() {
      cfgError.value = '';
      const payload = {
        addr: form.addr.trim(),
        max_body_mb: Number(form.maxBodyMB),
        upstream_timeout_sec: Number(form.upstreamTimeoutSec),
      };
      if (tokenInput.value.trim()) payload.admin_token = tokenInput.value.trim();
      if (!payload.addr) { cfgError.value = t('监听地址不能为空'); return; }
      if (!(payload.max_body_mb > 0 && payload.max_body_mb <= 1024)) { cfgError.value = t('单次请求体上限需在 1-1024 MB 之间'); return; }
      if (!(payload.upstream_timeout_sec > 0 && payload.upstream_timeout_sec <= 600)) { cfgError.value = t('上游超时需在 1-600 秒之间'); return; }
      saving.value = true;
      try {
        const ok = await actions.updateConfig(payload);
        if (ok) {
          tokenInput.value = '';
          form.clearToken = false;
          actions.notify(t('配置已保存（监听地址下次启动生效，单次上限与超时已立即生效）'));
        }
      } finally {
        saving.value = false;
      }
    }

    async function clearToken() {
      if (await actions.askConfirm(t('清除管理令牌？清除后 /admin/api/* 将不再需要 Authorization 头。'), { title: t('清除令牌'), okText: t('清除') })) {
        await actions.clearAdminToken();
      }
    }

    async function createDB() {
      dbError.value = '';
      if (!newPath.value.trim()) { dbError.value = t('请填写磁盘路径（可为绝对路径，如 D:\\cache\\extra.db）'); return; }
      creating.value = true;
      try {
        const created = await actions.createCacheDB(newName.value.trim(), newPath.value.trim());
        if (created) { newName.value = ''; newPath.value = ''; }
      } finally {
        creating.value = false;
      }
    }

    async function setDefault(db) {
      await actions.setDefaultCacheDB(db);
    }
    async function removeDB(db) {
      await actions.deleteCacheDB(db);
    }

    function dbName(id) {
      const d = (state.sqliteDBs || []).find(x => x.id === id);
      return d ? displayName(d.name) : id;
    }
    function groupDBLabel(g) {
      if (!g.cache_db_id) {
        const def = cacheDBs.value.find(d => d.is_default);
        return def ? t('默认（{name}）', { name: displayName(def.name) }) : t('默认');
      }
      return dbName(g.cache_db_id);
    }
    const configHint = computed(() => t('监听地址保存后下次启动生效（需重启）；单次请求体上限与上游超时立即生效。scripts\\start.bat 与 restart.bat 会沿用这里保存的地址。'));
    const pathPlaceholder = computed(() => t('D:\\data\\extra.db 或 E:\\mock\\cache.db'));

    const migration = computed(() => state.migration);
    const migrationSource = computed(() => (migration.value ? dbName(migration.value.source_db_id) : ''));
    const migrationTarget = computed(() => (migration.value ? dbName(migration.value.target_db_id) : ''));
    const migrationGroup = computed(() => {
      if (!migration.value) return '';
      const g = (state.groups || []).find(x => x.id === migration.value.group_id);
      return g ? displayName(g.name) : migration.value.group_id;
    });

    async function resumePending() {
      migrating.value = true;
      try {
        await actions.resumeMigration();
      } finally {
        migrating.value = false;
      }
    }

    async function checkpoint() {
      checking.value = true;
      try {
        await actions.checkpointWAL();
      } finally {
        checking.value = false;
      }
    }

    onMounted(refresh);

    return {
      state, actions, form, tokenInput, saving, cfgError, cfg,
      newName, newPath, creating, dbError, cacheDBs, systemDB,
      refresh, saveConfig, clearToken, createDB, setDefault, removeDB, fmtBytes, groupDBLabel,
      configHint, pathPlaceholder,
      migrating, checking, migration, migrationSource, migrationTarget, migrationGroup,
      resumePending, checkpoint,
    };
  },
  template: `
  <section class="view">
    <header class="view-head">
      <div>
        <span class="eyebrow">{{ $t('基础配置与数据存储') }}</span>
        <h2>{{ $t('设置') }}</h2>
        <p class="muted">{{ $t('监听地址与代理上限在这里修改；缓存按分组绑定到某个 SQLite 文件，可在任意磁盘路径新建。') }}</p>
      </div>
      <button class="btn" :disabled="state.configLoading || state.sqliteLoading" @click="refresh">
        <icon name="refresh" :size="16"/>{{ $t('刷新') }}
      </button>
    </header>

    <section v-if="migration" class="card settings-card migration-banner">
      <h3><icon name="alert" :size="17"/> {{ $t('有未完成的缓存迁移') }}</h3>
      <p class="muted small">
        {{ $t('分组「{group}」正在从「{source}」迁移到「{target}」，阶段：{phase}，已复制 {entries} 条（{size}）。迁移期间该组缓存写入被拒绝（请求仍正常回源）；重启后可在这里继续。', {
          group: migrationGroup, source: migrationSource, target: migrationTarget,
          phase: migration.phase, entries: migration.entries, size: fmtBytes(migration.bytes || 0),
        }) }}
      </p>
      <p class="muted small">
        {{ $t('若之前中断或失败，请点「恢复迁移」按原目标继续（复制→校验→改绑→清理，各步幂等）；源数据与旧绑定在校验通过前保持不变。') }}
      </p>
      <footer class="settings-foot">
        <button class="btn btn-primary" :disabled="migrating" @click="resumePending">
          <icon name="refresh" :size="15"/>{{ migrating ? $t('恢复中…') : $t('恢复迁移') }}
        </button>
      </footer>
    </section>

    <div class="settings-grid">
      <section class="card settings-card">
        <h3><icon name="sliders" :size="17"/> {{ $t('基础配置') }}</h3>
        <p class="muted small">{{ configHint }}</p>
        <div v-if="cfg" class="field">
          <span>{{ $t('当前实际监听') }}</span>
          <code class="mono">{{ cfg.current_addr || $t('（未知）') }}</code>
        </div>
        <label class="field">
          <span>{{ $t('监听地址') }} <em>{{ $t('host:port，如 127.0.0.1:9000 或 0.0.0.0:9000') }}</em></span>
          <input v-model="form.addr" class="input mono" spellcheck="false">
        </label>
        <label class="field">
          <span>{{ $t('单次请求/响应体上限（MB）') }}</span>
          <input v-model.number="form.maxBodyMB" type="number" min="1" max="1024" class="input" >
        </label>
        <label class="field">
          <span>{{ $t('上游超时（秒）') }}</span>
          <input v-model.number="form.upstreamTimeoutSec" type="number" min="1" max="600" class="input">
        </label>
        <label class="field">
          <span>{{ $t('管理令牌') }} <em>{{ cfg && cfg.admin_token_set ? $t('当前已设置；留空不修改') : $t('当前未设置；填写后启用') }}</em></span>
          <input v-model="tokenInput" type="password" class="input mono" autocomplete="new-password" :placeholder="$t('至少 4 个字符')">
        </label>
        <div v-if="cfg && cfg.admin_token_set" class="field-hint">
          <button class="link-btn" @click="clearToken">{{ $t('清除当前令牌') }}</button>
        </div>
        <div v-if="cfgError" class="alert alert-error"><icon name="alert" :size="16"/><span>{{ cfgError }}</span></div>
        <footer class="settings-foot">
          <button class="btn btn-primary" :disabled="saving" @click="saveConfig">
            <icon name="check" :size="15"/>{{ saving ? $t('保存中…') : $t('保存配置') }}
          </button>
        </footer>
      </section>

      <section class="card settings-card">
        <h3><icon name="database" :size="17"/> {{ $t('SQLite 文件') }}</h3>
        <p class="muted small">{{ $t('系统库存分组、规则、日志与设置；每组统一使用一个缓存库，可多组共用同一库。') }}</p>
        <div v-if="systemDB" class="db-row">
          <div class="db-row-copy">
            <strong>{{ $name(systemDB.name) }} <span class="chip">{{ $t('系统库') }}</span></strong>
            <code class="mono tiny">{{ systemDB.path }}</code>
          </div>
        </div>
        <div v-for="d in cacheDBs" :key="d.id" class="db-row">
          <div class="db-row-copy">
            <strong>
              {{ $name(d.name) }}
              <span v-if="d.is_default" class="chip chip-accent">{{ $t('默认') }}</span>
              <span class="chip">{{ $t('{groups} 组 · {entries} 条 · {size}', { groups: d.group_count, entries: d.entry_count, size: fmtBytes(d.total_bytes) }) }}</span>
            </strong>
            <code class="mono tiny">{{ d.path }}</code>
          </div>
          <div class="db-row-actions">
            <button v-if="!d.is_default" class="btn btn-sm" @click="setDefault(d)" :disabled="!!state.migration || migrating">{{ $t('设为默认') }}</button>
            <button v-if="d.id" class="btn btn-sm btn-danger-ghost" @click="removeDB(d)" :disabled="d.is_default || d.group_count > 0" :title="$t('仅删除登记行，不删物理文件')">
              <icon name="trash" :size="14"/>{{ $t('删登记') }}
            </button>
          </div>
        </div>
        <p v-if="!cacheDBs.length" class="muted small">{{ $t('暂无缓存库登记。') }}</p>
        <div v-if="state.sqliteError" class="alert alert-error"><icon name="alert" :size="16"/><span>{{ state.sqliteError }}</span></div>
        <footer class="settings-foot">
          <button class="btn btn-sm" :disabled="checking" @click="checkpoint" :title="$t('运行中的库直接拷贝需同时带上 -wal/-shm；先合并再停机备份更稳')">
            <icon name="database" :size="14"/>{{ checking ? $t('合并中…') : $t('合并 WAL（备份前）') }}
          </button>
          <span class="muted small">{{ $t('备份：停机后只复制 .db；运行中复制必须同时带上 -wal 与 -shm。') }}</span>
        </footer>

        <div class="db-create">
          <h4>{{ $t('新建缓存库') }}</h4>
          <label class="field"><span>{{ $t('名称') }} <em>{{ $t('可选') }}</em></span><input v-model="newName" class="input" :placeholder="$t('例如：大盘缓存库')"></label>
          <label class="field"><span>{{ $t('磁盘路径') }}</span>
            <input v-model="newPath" class="input mono" spellcheck="false" :placeholder="pathPlaceholder">
            <small class="field-hint">{{ $t('可填写任意磁盘绝对路径，目录会自动创建并建表；不要填 -wal/-shm/-journal 伴生文件。') }}</small>
          </label>
          <div v-if="dbError" class="alert alert-error"><icon name="alert" :size="16"/><span>{{ dbError }}</span></div>
          <button class="btn btn-primary" :disabled="creating" @click="createDB">
            <icon name="plus" :size="15"/>{{ creating ? $t('创建中…') : $t('创建缓存库') }}
          </button>
        </div>
      </section>
    </div>

    <section class="card settings-card">
      <h3><icon name="layers" :size="17"/> {{ $t('分组绑库') }}</h3>
      <p class="muted small">{{ $t('改绑前会先预览条目数/占用并二次确认；确认后整组缓存搬到目标库，迁移期间该组请求可能短暂失败。') }}</p>
      <div v-for="g in state.groups" :key="g.id" class="db-row">
        <div class="db-row-copy">
          <strong>{{ $name(g.name) }} <code class="mono tiny">/redirect/{{ g.slug }}</code></strong>
          <span class="muted small">{{ $t('当前：{db} · {rules} 条规则', { db: groupDBLabel(g), rules: g.rule_count }) }}</span>
        </div>
        <div class="db-row-actions">
          <template v-if="(state.sqliteDBs||[]).length">
            <button
              v-for="d in cacheDBs" :key="'m'+d.id"
              class="btn btn-sm"
              :disabled="g.cache_db_id === d.id || !!state.migration || migrating"
              @click="actions.migrateGroupCache(g, d.id)"
              :title="$t('迁移到 {name}', { name: $name(d.name) })"
            >{{ $t('迁到 {name}', { name: $name(d.name) }) }}</button>
            <button class="btn btn-sm" :disabled="!g.cache_db_id || !!state.migration || migrating" @click="actions.migrateGroupCache(g, '')">{{ $t('回默认库') }}</button>
          </template>
        </div>
      </div>
      <p v-if="!state.groups.length" class="muted small">{{ $t('还没有分组。') }}</p>
    </section>
  </section>`,
};
