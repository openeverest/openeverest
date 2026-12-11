import reactConfig from '@percona/eslint-config-react/flat-config.js';
import importPlugin from 'eslint-plugin-import';
import storybookPlugin from 'eslint-plugin-storybook';

export default [
  ...reactConfig,
  {
    files: ['**/*.stories.@(ts|tsx|js|jsx|mjs|cjs)'],
    plugins: {
      import: importPlugin,
      storybook: storybookPlugin,
    },
    rules: storybookPlugin.configs.recommended.overrides[0].rules,
  },
  {
    files: ['.storybook/main.@(js|cjs|mjs|ts)'],
    plugins: {
      storybook: storybookPlugin,
    },
    rules: storybookPlugin.configs.recommended.overrides[1].rules,
  },
  {
    plugins: {
      import: importPlugin,
    },
    settings: {
      'import/resolver': {
        typescript: {
          project: './tsconfig.json',
        },
      },
    },
    rules: {
      'import/no-restricted-paths': [
        'error',
        {
          zones: [
            {
              target: './src/**',
              from: './src/index.ts',
              message:
                "Do not import from the ui-lib package root barrel inside src/. Use a direct relative path (e.g. '../../../labeled-content') instead.",
            },
          ],
        },
      ],
      'no-restricted-imports': [
        'error',
        {
          patterns: [
            {
              group: ['@percona/ui-lib', '@percona/ui-lib/*'],
              message:
                'Do not import from the package itself inside src/. Use a direct relative path instead.',
            },
          ],
        },
      ],
    },
  },
];
