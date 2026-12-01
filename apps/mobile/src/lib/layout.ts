import { Platform, useWindowDimensions, type ViewStyle } from 'react-native';

/** Wide enough for the list and the selected alert side by side (a computer's window, an iPad). */
export function useWide(): boolean {
  return useWindowDimensions().width >= 760;
}

/** Single-column pages (settings, archive) stay readable in a wide window. */
export const pageWidth: ViewStyle = { width: '100%', maxWidth: 680, alignSelf: 'center' };

/** Header buttons: the phone's navigation bar pads them; on the web they'd touch the window's edge. */
export const headerInset: ViewStyle = Platform.OS === 'web' ? { marginHorizontal: 16 } : {};
