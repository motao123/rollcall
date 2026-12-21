// ESLint 扁平配置（仅开发期静态检查，运行时仍零依赖、零构建）。
//
// 覆盖两类文件：
//   1. 管理台原生 ES 模块 internal/web/dist/app*.js（browser + ES module）；
//   2. Node 侧零依赖脚本 tools/*.mjs、site/*.mjs、monitor-panel/build.mjs（node + ES module）。
//
// 规则只聚焦「逻辑错误与模块卫生」：未定义引用、未使用变量/导入、重复键/分支、
// 不可达代码、自赋值、稀疏数组等；不启用风格类规则，避免与手写代码的既有格式冲突。
// 公开页脚本（status.js / monitor.js / i18n.js 等经典脚本）暂不在此配置内：
// 它们依赖 tr()/window.RCI18N 等跨文件全局约定，需单独定义全局清单后再纳入。
import globals from 'globals';

const sharedRules = {
  'no-undef': 'error',
  'no-unused-vars': ['error', { args: 'none', caughtErrors: 'none', varsIgnorePattern: '^_', ignoreRestSiblings: true }],
  'no-redeclare': 'error',
  'no-dupe-keys': 'error',
  'no-duplicate-case': 'error',
  'no-unreachable': 'error',
  'no-fallthrough': 'error',
  'no-self-assign': 'error',
  'no-sparse-arrays': 'error',
  'no-cond-assign': ['error', 'except-parens'],
  'no-func-assign': 'error',
  'no-import-assign': 'error',
  'no-loss-of-precision': 'error',
  'no-unsafe-negation': 'error',
  'use-isnan': 'error',
  'valid-typeof': 'error',
};

export default [
  {
    ignores: ['node_modules/**', 'site/dist/**', '.auth/**'],
  },
  {
    files: ['internal/web/dist/app*.js'],
    languageOptions: {
      ecmaVersion: 2024,
      sourceType: 'module',
      globals: { ...globals.browser },
    },
    rules: sharedRules,
  },
  {
    files: ['tools/*.mjs', 'site/*.mjs', 'monitor-panel/build.mjs'],
    languageOptions: {
      ecmaVersion: 2024,
      sourceType: 'module',
      globals: { ...globals.node },
    },
    rules: sharedRules,
  },
];
