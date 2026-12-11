import reactConfig from '@percona/eslint-config-react/flat-config.js';

export default [
  ...reactConfig,
  {
    rules: {
      'no-restricted-imports': [
        'error',
        {
          patterns: [
            {
              group: ['**/utils/rbac', 'utils/rbac', './rbac'],
              importNames: ['can', 'canAll', 'cannot'],
              message:
                'Check permissions through the hooks in hooks/rbac: they build the RBAC object for the resource.',
            },
          ],
        },
      ],
    },
  },
  {
    files: ['src/hooks/rbac/**', 'src/utils/rbac.test.ts'],
    rules: { 'no-restricted-imports': 'off' },
  },
  {
    files: ['.e2e/**/*.{js,ts}'],
    rules: {
      'no-useless-constructor': ['off'],
      '@typescript-eslint/no-useless-constructor': ['off'],
      'lines-between-class-members': 'off',
      semi: 'error',
      'no-empty-function': 'off',
      'space-before-function-paren': 'error',
      'space-before-blocks': 'error',
      'space-infix-ops': 'error',
      'space-in-parens': 'error',
      'object-curly-spacing': ['error', 'always'],
    },
  },
];
