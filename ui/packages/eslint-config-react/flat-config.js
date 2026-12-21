const { FlatCompat } = require("@eslint/eslintrc");
const js = require("@eslint/js");

const legacyConfig = require("./eslint-config");
const { ignorePatterns, ...config } = legacyConfig;

const compat = new FlatCompat({
  baseDirectory: __dirname,
  recommendedConfig: js.configs.recommended,
  allConfig: js.configs.all,
});

const normalizePlugin = (plugin) =>
  !plugin.rules && plugin.default ? plugin.default : plugin;

module.exports = [
  {
    files: ["**/*.{ts,tsx}"],
  },
  {
    ignores: [
      "**/*.{js,cjs,mjs}",
      "**/.*",
      ...ignorePatterns.map((pattern) =>
        pattern.includes(".") ? pattern : `${pattern}/**`,
      ),
    ],
  },
  ...compat.config(config).map((entry) =>
    entry.plugins
      ? {
          ...entry,
          plugins: Object.fromEntries(
            Object.entries(entry.plugins).map(([name, plugin]) => [
              name,
              normalizePlugin(plugin),
            ]),
          ),
        }
      : entry,
  ),
];
