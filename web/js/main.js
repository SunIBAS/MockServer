import Icon from './icons.js';
import { ui } from './ui.js';
import {
  state, actions, pageMeta, applyTheme,
} from './store.js';
import { i18n, t, toggleLang, applyLang } from './i18n.js';
import { displayName, localizeSummary } from './utils.js';
import OverviewView from './views/Overview.js';
import ConsoleView from './views/Console.js';
import RulesView from './views/RulesView.js';
import RuleEditorView from './views/RuleEditor.js';
import DatasetsView from './views/DatasetsView.js';
import RelationsView from './views/RelationsView.js';
import PromptsView from './views/PromptsView.js';
import CacheView from './views/CacheView.js';
import LogsView from './views/LogsView.js';
import SettingsView from './views/SettingsView.js';
import HelpView from './views/HelpView.js';

const { createApp, computed, onMounted, watch } = window.Vue;

const VIEWS = {
  overview: OverviewView,
  console: ConsoleView,
  rules: RulesView,
  rule: RuleEditorView,
  datasets: DatasetsView,
  relations: RelationsView,
  prompts: PromptsView,
  cache: CacheView,
  logs: LogsView,
  settings: SettingsView,
  help: HelpView,
};

const NAV = [
  { key: 'overview', path: '/overview', label: '概览', icon: 'overview' },
  { key: 'prompts', path: '/prompts', label: 'AI 提示词', icon: 'wand' },
  { key: 'console', path: '/console', label: '调试台', icon: 'console' },
  { key: 'rules', path: '/rules', label: '规则', icon: 'rules' },
  { key: 'datasets', path: '/datasets', label: '数据集', icon: 'database' },
  { key: 'relations', path: '/relations', label: '关联', icon: 'link' },
  { key: 'cache', path: '/cache', label: '缓存', icon: 'cache' },
  { key: 'logs', path: '/logs', label: '日志', icon: 'logs' },
  { key: 'settings', path: '/settings', label: '设置', icon: 'sliders' },
  { key: 'help', path: '/help', label: '帮助', icon: 'help' },
];

const App = {
  name: 'App',
  setup() {
    const meta = pageMeta;
    const currentView = computed(() => VIEWS[state.route.name] || OverviewView);
    const viewKey = computed(() => state.route.name + ':' + (state.route.id || ''));
    const nav = NAV.map(item => ({ ...item, active: () => (item.key === 'rules' ? ['rules', 'rule'].includes(state.route.name) : state.route.name === item.key) }));

    function go(path) {
      actions.navigate(path);
    }

    onMounted(() => {
      applyLang();
      applyTheme();
      actions.refreshAll();
    });

    watch(meta, m => {
      document.title = `${m.title} · Mock Server`;
    }, { immediate: true });

    return {
      state, actions, meta, currentView, viewKey, nav, go, i18n, toggleLang,
      themeLabel: computed(() => t(state.theme === 'dark' ? '切换到浅色' : '切换到深色')),
      langLabel: computed(() => (i18n.lang === 'en' ? t('切换到中文') : '切换到英文')),
      langShort: computed(() => (i18n.lang === 'en' ? '中文' : 'EN')),
    };
  },
  template: `
  <div class="app-shell">
    <header class="topbar">
      <button class="brand" @click="go('/overview')" :title="$t('回到概览')">
        <span class="brand-mark"><icon name="zap" :size="18"/></span>
        <span class="brand-copy">
          <strong>Mock Server</strong>
          <small>{{ $t('缓存代理 · 双请求编排') }}</small>
        </span>
      </button>
      <nav class="main-nav" :aria-label="$t('主导航')">
        <button v-for="item in nav" :key="item.key" class="nav-item" :class="{ active: item.active() }" @click="go(item.path)">
          <icon :name="item.icon" :size="16"/><span>{{ $t(item.label) }}</span>
        </button>
      </nav>
      <div class="topbar-actions">
        <span class="status-pill"><span class="dot dot-live"></span>{{ $t('运行中') }}</span>
        <button class="btn btn-ghost btn-sm btn-lang" :title="langLabel" :aria-label="langLabel" @click="toggleLang">{{ langShort }}</button>
        <button class="btn btn-ghost btn-icon" :title="themeLabel" :aria-label="themeLabel" @click="actions.toggleTheme">
          <icon :name="state.theme === 'dark' ? 'sun' : 'moon'" :size="17"/>
        </button>
      </div>
    </header>

    <main class="app-main">
      <component :is="currentView" :key="viewKey"/>
    </main>

    <toasts/>
    <confirm-dialog v-if="state.confirm" :data="state.confirm" @close="actions.resolveConfirm"/>
  </div>`,
};

const app = createApp(App);
app.config.globalProperties.$t = t;
app.config.globalProperties.$name = displayName;
app.config.globalProperties.$summary = localizeSummary;
app.component('icon', Icon);
for (const [name, comp] of Object.entries(ui)) {
  app.component(name, comp);
}
app.mount('#app');
