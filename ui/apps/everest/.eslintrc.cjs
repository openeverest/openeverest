// Authorization boundaries (docs/ui/architecture/rbac.md):
// - consumers import review hooks from the `hooks/api/self-access-reviews`
//   barrel, never its internals or the review transport in
//   `utils/self-access-reviews`;
// - only the auth provider and the SSO callback in App begin, commit or clear
//   a session.
const reviewInternals = {
  group: ['hooks/api/self-access-reviews/*', 'utils/self-access-reviews/*'],
  message:
    'Import authorization reviews from the hooks/api/self-access-reviews barrel.',
};
const generatedOpenApi = {
  group: ['**/api/openapi/*'],
  message:
    'Import generated OpenAPI files by their @generated/* alias from tsconfig.json.',
};
const sessionLifecycle = {
  name: 'api/session-token',
  importNames: [
    'beginAuthorizationSession',
    'clearAccessToken',
    'clearAuthorizationSession',
    'commitAccessToken',
    'commitSsoAccessToken',
  ],
  message: 'The session lifecycle is owned by the auth provider.',
};

// Core never names a plugin (#4012): it reaches a plugin's pages only through
// what the plugin declares, such as a `providerCatalog` extension point, so
// a path like '/plugins/plugin-hub' must not be written into the UI, nor the
// name alone, which a template such as `/plugins/${name}` would hide. Module
// paths, such as 'hooks/api/plugins/...', are not plugin paths. esquery
// regexes can't hold a '/', hence \x2F.
const pluginPath = '\\x2Fplugins\\x2F[\\w.~-]';
const modulePath =
  ':matches(ImportDeclaration, ImportExpression, ExportNamedDeclaration, ExportAllDeclaration) > Literal';
const hardCodedPluginPathMessage =
  'Do not hard-code a plugin path: build it from the plugin name the API returns.';
const pluginNameMessage =
  'Core must not name a plugin: use what the plugin declares.';
const noHardCodedPluginPaths = [
  'error',
  {
    selector: `Literal[value=/${pluginPath}/]:not(${modulePath})`,
    message: hardCodedPluginPathMessage,
  },
  {
    selector: `TemplateElement[value.raw=/${pluginPath}/]`,
    message: hardCodedPluginPathMessage,
  },
  {
    selector: 'Literal[value=/plugin-hub/]',
    message: pluginNameMessage,
  },
  {
    selector: 'TemplateElement[value.raw=/plugin-hub/]',
    message: pluginNameMessage,
  },
];

module.exports = {
  root: true,
  extends: ['@openeverest/eslint-config-react'],
  rules: {
    'no-restricted-imports': [
      'error',
      {
        paths: [sessionLifecycle],
        patterns: [reviewInternals, generatedOpenApi],
      },
    ],
    'no-restricted-syntax': noHardCodedPluginPaths,
  },
  overrides: [
    {
      files: [
        'src/hooks/api/self-access-reviews/**',
        'src/utils/self-access-reviews/**',
      ],
      rules: {
        'no-restricted-imports': [
          'error',
          { paths: [sessionLifecycle], patterns: [generatedOpenApi] },
        ],
      },
    },
    {
      files: ['src/contexts/auth/**', 'src/App.tsx'],
      rules: {
        'no-restricted-imports': [
          'error',
          { patterns: [reviewInternals, generatedOpenApi] },
        ],
      },
    },
    {
      files: ['**/*.test.ts', '**/*.test.tsx', '**/__mocks__/**'],
      rules: {
        'no-restricted-imports': ['error', { patterns: [generatedOpenApi] }],
        'no-restricted-syntax': 'off',
      },
    },
  ],
};
