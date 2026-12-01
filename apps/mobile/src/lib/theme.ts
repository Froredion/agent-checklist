// Every color the app uses lives here, once for light and once for dark. Screens read them with useColors(), and
// eslint.config.js rejects color literals anywhere else, so a new screen gets dark mode without thinking about it.
import { DarkTheme, DefaultTheme, type Theme } from 'expo-router';
import { useAppScheme } from './appearance';

const light = {
  background: '#F2F2F7',
  card: '#FFFFFF',
  text: '#111114',
  secondary: '#6B6B73',
  border: '#E3E3E8',
  // Brand green (apps/web, emails, the icon), darkened so white text on it stays readable.
  tint: '#15803D',
  tintText: '#FFFFFF',
  danger: '#D93025',
  warning: '#B26A00',
  warningText: '#FFFFFF',
  success: '#1E8E3E',
  noticeBackground: '#FFF4E0',
  input: '#FFFFFF',
  // A checklist item's priority badge: gold, silver and bronze for #1, #2, #3, each with its own text color.
  rank1: '#E8B100',
  rank1Text: '#2B1F00',
  rank2: '#C3CAD2',
  rank2Text: '#1F2328',
  rank3: '#B8692C',
  rank3Text: '#FFFFFF',
};

const dark: typeof light = {
  background: '#000000',
  card: '#1C1C1E',
  text: '#F2F2F7',
  secondary: '#9A9AA2',
  border: '#2C2C2E',
  tint: '#3DDC84',
  tintText: '#06210F',
  danger: '#FF6B5E',
  warning: '#FFB547',
  warningText: '#2B1A00',
  success: '#5BD17A',
  noticeBackground: '#2E2410',
  input: '#1C1C1E',
  rank1: '#F5C542',
  rank1Text: '#2B1F00',
  rank2: '#AEB6BF',
  rank2Text: '#15181C',
  rank3: '#D98A4E',
  rank3Text: '#2A1405',
};

export type Colors = typeof light;

export function useColors(): Colors {
  return useAppScheme() === 'dark' ? dark : light;
}

/** For things that take a scheme rather than colors, like TextInput's keyboardAppearance. */
export function useScheme(): 'light' | 'dark' {
  return useAppScheme();
}

/** Headers, back buttons and screen backgrounds in Expo Router, built from the same palette. */
export function navigationTheme(scheme: 'light' | 'dark'): Theme {
  const c = scheme === 'dark' ? dark : light;
  const base = scheme === 'dark' ? DarkTheme : DefaultTheme;
  return {
    ...base,
    colors: {
      ...base.colors,
      // Back buttons and other header items: neutral, like the rest of the secondary controls.
      primary: c.text,
      background: c.background,
      card: c.background,
      text: c.text,
      border: c.border,
      notification: c.danger,
    },
  };
}
