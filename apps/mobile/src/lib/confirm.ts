import { Alert } from 'react-native';

/** Ask before doing something that's hard to undo. */
export function confirm(title: string, message: string, action: string, onConfirm: () => void): void {
  Alert.alert(title, message, [
    { text: 'Cancel', style: 'cancel' },
    { text: action, style: 'destructive', onPress: onConfirm },
  ]);
}
