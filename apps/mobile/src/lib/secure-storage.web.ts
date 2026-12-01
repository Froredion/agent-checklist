// On the web and in the desktop app (a webview), the session is kept in localStorage as a browser keeps any sign-in:
// there is no keychain to hold a key, so encrypting it here would only hide it next to its own key.
export const encryptedStorage = {
  async getItem(key: string): Promise<string | null> {
    return localStorage.getItem(key);
  },
  async setItem(key: string, value: string): Promise<void> {
    localStorage.setItem(key, value);
  },
  async removeItem(key: string): Promise<void> {
    localStorage.removeItem(key);
  },
};
