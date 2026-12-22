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
    rules: {
      'import/no-anonymous-default-export': 'off',
      'storybook/await-interactions': 'error',
      'storybook/context-in-play-function': 'error',
      'storybook/default-exports': 'error',
      'storybook/hierarchy-separator': 'warn',
      'storybook/no-redundant-story-name': 'warn',
      'storybook/prefer-pascal-case': 'warn',
      'storybook/story-exports': 'error',
      'storybook/use-storybook-expect': 'error',
      'storybook/use-storybook-testing-library': 'error',
    },
  },
  {
    files: ['.storybook/main.@(js|cjs|mjs|ts)'],
    plugins: {
      storybook: storybookPlugin,
    },
    rules: {
      'storybook/no-uninstalled-addons': 'error',
    },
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
