// Per-browser notification switch and live permission status in Settings -> Notifications.
import {
  browserEnabled,
  onPermissionChange,
  permissionState,
  requestBrowserPermission,
  setBrowserEnabled,
} from '../session/card/notify';
import { $ } from './dom';

const toggle = $<HTMLInputElement>('#browser-notify');
const status = $<HTMLElement>('#browser-notify-status');

function render() {
  const state = permissionState();
  const enabled = browserEnabled();
  toggle.disabled = state === 'unsupported';
  toggle.checked = state === 'granted' && enabled;

  if (state === 'unsupported') {
    status.textContent =
      'Unavailable — notifications need a secure context (https or localhost) and a browser that supports them.';
  } else if (state === 'denied') {
    status.textContent =
      "Blocked — allow notifications for this site in your browser's site settings (for example, the lock or site-info icon next to the address bar), then come back.";
  } else if (state === 'granted') {
    status.textContent = enabled
      ? 'Allowed'
      : 'Allowed — off in this browser (browser permission can only be revoked in browser settings).';
  } else {
    status.textContent = 'Not asked yet — turn this on to get browser notifications.';
  }
}

toggle.onchange = async () => {
  const on = toggle.checked;
  setBrowserEnabled(on);
  if (on && permissionState() === 'default') await requestBrowserPermission();
  render();
};

onPermissionChange(render);
render();
