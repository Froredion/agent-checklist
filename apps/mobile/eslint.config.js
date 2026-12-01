// https://docs.expo.dev/guides/using-eslint/
const { defineConfig } = require('eslint/config');
const expoConfig = require('eslint-config-expo/flat');

module.exports = defineConfig([
  expoConfig,
  {
    ignores: ['dist/*'],
  },
  // Colors come from src/lib/theme.ts (useColors), so light and dark mode stay in one place.
  {
    files: ['src/**/*.{ts,tsx}'],
    ignores: ['src/lib/theme.ts'],
    rules: {
      'no-restricted-syntax': [
        'error',
        {
          selector: 'Literal[value=/^#([0-9a-fA-F]{3,4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$/]',
          message: 'Use a color from useColors() (src/lib/theme.ts) instead of a hex literal.',
        },
        {
          selector: 'Literal[value=/^(rgb|rgba|hsl|hsla)\\(/]',
          message: 'Use a color from useColors() (src/lib/theme.ts) instead of a color function.',
        },
        {
          selector: 'Property[key.name=/[cC]olor$/] > Literal[value=/^(white|black|red|green|blue|gray|grey|orange|yellow)$/]',
          message: 'Use a color from useColors() (src/lib/theme.ts) instead of a named color.',
        },
      ],
    },
  },
]);
