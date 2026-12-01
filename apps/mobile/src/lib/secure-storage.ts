// Encrypted storage for the Supabase session.
//
// Expo's Supabase guide stores the session in expo-sqlite's `localStorage`; Supabase's Expo tutorial adds encryption
// because the Keychain/Keystore (expo-secure-store) can reject values above ~2 KB, and a session is bigger than that.
// This combines the two: the session is sealed with AES-256-GCM (expo-crypto), the ciphertext goes to `localStorage`,
// and only the 32-byte key lives in expo-secure-store.
import './local-storage';
import { AESEncryptionKey, AESSealedData, aesDecryptAsync, aesEncryptAsync } from 'expo-crypto';
import * as SecureStore from 'expo-secure-store';

// AFTER_FIRST_UNLOCK so a token refresh while the app wakes in the background can still read the key.
const keyOptions: SecureStore.SecureStoreOptions = { keychainAccessible: SecureStore.AFTER_FIRST_UNLOCK };

// SecureStore keys may only contain alphanumerics, ".", "-" and "_".
const keyName = (key: string) => `enc.${key.replace(/[^A-Za-z0-9._-]/g, '_')}`;

function utf8ToBytes(text: string): Uint8Array {
  return new TextEncoder().encode(text);
}

function bytesToUtf8(bytes: Uint8Array): string {
  let encoded = '';
  for (const b of bytes) encoded += `%${b.toString(16).padStart(2, '0')}`;
  return decodeURIComponent(encoded);
}

async function getKey(key: string, create: boolean): Promise<AESEncryptionKey | null> {
  const hex = await SecureStore.getItemAsync(keyName(key), keyOptions);
  if (hex) return (await AESEncryptionKey.import(hex, 'hex')) as AESEncryptionKey;
  if (!create) return null;
  const fresh = (await AESEncryptionKey.generate(256)) as AESEncryptionKey;
  await SecureStore.setItemAsync(keyName(key), await fresh.encoded('hex'), keyOptions);
  return fresh;
}

export const encryptedStorage = {
  async getItem(key: string): Promise<string | null> {
    const sealed = localStorage.getItem(key);
    if (sealed == null) return null;
    try {
      const aesKey = await getKey(key, false);
      if (!aesKey) throw new Error('missing key');
      const plain = await aesDecryptAsync(AESSealedData.fromCombined(sealed), aesKey, { output: 'bytes' });
      return bytesToUtf8(plain as Uint8Array);
    } catch {
      // Key lost (e.g. app reinstalled with restored data) or data tampered with: treat as signed out.
      await this.removeItem(key);
      return null;
    }
  },

  async setItem(key: string, value: string): Promise<void> {
    const aesKey = await getKey(key, true);
    const sealed = await aesEncryptAsync(utf8ToBytes(value), aesKey!);
    localStorage.setItem(key, (await sealed.combined('base64')) as string);
  },

  async removeItem(key: string): Promise<void> {
    localStorage.removeItem(key);
    await SecureStore.deleteItemAsync(keyName(key), keyOptions);
  },
};
