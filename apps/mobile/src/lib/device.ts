import { Platform } from 'react-native';

/** The web build runs in a browser or the desktop app (apps/desktop): on a computer, not a phone. */
export const isComputer = Platform.OS === 'web';

/** "phone" or "computer", for text that names this device. */
export const deviceWord = isComputer ? 'computer' : 'phone';
