import { askNative, inDesktopApp } from '@/lib/desktop';

// React Native's Alert does nothing on the web, so a browser uses its own dialog. The desktop app can't: on macOS its
// webview has no window.confirm, which returns false without showing anything, so it asks through Tauri instead.
export function confirm(title: string, message: string, action: string, onConfirm: () => void): void {
  if (inDesktopApp) {
    askNative(title, message, action).then((yes) => {
      if (yes) onConfirm();
    });
  } else if (window.confirm(`${title}\n\n${message}`)) {
    onConfirm();
  }
}
