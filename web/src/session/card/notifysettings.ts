// Per-browser notification switch and live permission status in Settings -> Notifications.
import { $ } from '../../lib/dom';
import {
  browserEnabled,
  onPermissionChange,
  permissionState,
  requestBrowserPermission,
  setBrowserEnabled,
} from './notify';

const toggle = $<HTMLInputElement>('#browser-notify');
const status = $<HTMLElement>('#browser-notify-status');

function render() {
  const state = permissionState();
  const enabled = browserEnabled();
  toggle.disabled = state === 'unsupported';
  toggle.checked = state === 'granted' && enabled;

  if (state === 'unsupported') {
    status.textContent =
      'Unavailable. Notifications need a secure context (https or localhost) and a browser that supports them.';
  } else if (state === 'denied') {
    status.textContent =
      "Blocked. Allow notifications for this site in your browser's site settings (for example, the lock or site-info icon next to the address bar), then come back.";
  } else if (state === 'granted') {
    status.textContent = enabled ? 'Allowed' : 'Allowed, but off in this browser.';
  } else {
    status.textContent = 'Not asked yet. Turn this on to get browser notifications.';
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
