// Settings › Voice: which engine types and which reads replies (saved in your settings file), the browser voice
// (this browser), and installing or removing the local voices (internal/voice: Piper, whisper.cpp) from here.
import { type LocalVoices, VoiceEngine } from '../types/voice';
import { post } from './api';
import { $, confirmBox, toast } from './dom';
import { onPrefs, prefs, setPrefs } from './prefs';
import { enhance } from './select';
import { onSettingsOpen } from './settings';
import { browserVoice, browserVoices, localVoices, setBrowserVoice, speak } from './speech';

const options = (select: HTMLSelectElement, list: [string, string][]) =>
  select.replaceChildren(
    ...list.map(([value, text]) => Object.assign(document.createElement('option'), { value, text })),
  );

const input = $<HTMLSelectElement>('#voice-input'),
  output = $<HTMLSelectElement>('#voice-output'),
  voiceName = $<HTMLSelectElement>('#voice-name'),
  readAloud = $<HTMLSelectElement>('#read-aloud'),
  bargeIn = $<HTMLSelectElement>('#barge-in'),
  model = $<HTMLSelectElement>('#voice-model'),
  installSpeak = $<HTMLButtonElement>('#voice-install-speak'),
  installTyping = $<HTMLButtonElement>('#voice-install-typing'),
  remove = $<HTMLButtonElement>('#voice-remove'),
  speakStatus = $('#voice-speak-status'),
  typingStatus = $('#voice-typing-status'),
  progress = $('#voice-progress');

options(input, [
  [VoiceEngine.Auto, 'Auto'],
  [VoiceEngine.Local, 'Local (whisper.cpp)'],
  [VoiceEngine.Browser, 'Browser'],
]);
options(output, [
  [VoiceEngine.Auto, 'Auto'],
  [VoiceEngine.Local, 'Local (Piper)'],
  [VoiceEngine.Browser, 'Browser'],
]);
options(readAloud, [
  ['voice', 'In voice mode'],
  ['always', 'Always'],
]);
options(bargeIn, [
  ['on', 'On'],
  ['off', 'Off: Esc interrupts'],
]);
options(model, [
  ['base.en', 'base.en · 148MB'],
  ['tiny.en', 'tiny.en · 78MB, faster'],
]);
input.onchange = () => setPrefs({ voiceInput: input.value as VoiceEngine });
output.onchange = () => setPrefs({ voiceOutput: output.value as VoiceEngine });
readAloud.onchange = () => setPrefs({ readAloud: readAloud.value as 'voice' | 'always' });
bargeIn.onchange = () => setPrefs({ voiceBargeIn: bargeIn.value as 'on' | 'off' });
voiceName.onchange = () => {
  setBrowserVoice(voiceName.value);
  void speak('This is how replies will sound.');
};
for (const select of [input, output, readAloud, bargeIn, voiceName, model]) enhance(select);
const sync = () => {
  input.value = prefs().voiceInput;
  output.value = prefs().voiceOutput;
  readAloud.value = prefs().readAloud;
  bargeIn.value = prefs().voiceBargeIn;
};
onPrefs(sync);
sync();

/** List the browser's voices, this computer's own first (they work offline). */
async function fillVoices() {
  const voices = (await browserVoices()).sort((a, b) => Number(b.localService) - Number(a.localService));
  options(voiceName, [
    ['', 'Automatic'],
    ...voices.map(voice => [voice.name, `${voice.name}${voice.localService ? '' : ' · online'}`] as [string, string]),
  ]);
  voiceName.value = browserVoice();
}

let polling = 0;
/** Show what's installed and how an install is going; while one runs, ask again each second. */
function show(state: LocalVoices) {
  speakStatus.textContent = state.speak
    ? `Installed: ${state.voice}`
    : state.canSpeak
      ? 'Natural voices for spoken replies, about 90MB'
      : 'Linux only: on this computer replies use its own voices, which already work offline';
  typingStatus.textContent = state.typing
    ? `Installed: ${state.model}`
    : 'Private voice typing in any browser, no live words';
  installSpeak.disabled = state.installing || !state.canSpeak || state.speak;
  installSpeak.textContent = state.speak ? 'Installed' : 'Install';
  installTyping.disabled = state.installing;
  installTyping.textContent = state.typing && state.model === model.value ? 'Installed' : 'Install';
  if (state.typing && state.model === model.value) installTyping.disabled = true;
  remove.disabled = state.installing || !(state.speak || state.typing);
  progress.hidden = !state.installing && !state.error;
  progress.textContent = state.installing ? `${state.progress ?? 'Working'}\u2026` : (state.error ?? '');
  progress.classList.toggle('err', !state.installing && !!state.error);
  clearTimeout(polling);
  if (state.installing) polling = window.setTimeout(refresh, 1000);
}
const refresh = async () => show(await localVoices(true));
model.addEventListener('change', () => void refresh());

/** Ask the server to install or remove; it answers with the new state, or why not. */
async function act(body: object) {
  try {
    show(await post('voice', body));
  } catch (e) {
    toast(`Local voices: ${(e as Error).message}`);
    void refresh();
  }
}
installSpeak.onclick = () => act({ op: 'install', speak: true });
installTyping.onclick = () => act({ op: 'install', typing: true, model: model.value });
remove.onclick = async () => {
  if (
    await confirmBox(
      'Remove local voices?',
      'This deletes Piper, whisper.cpp and their models from ~/.drawa/voices. The browser’s own speech still works.',
      'Remove',
    )
  )
    act({ op: 'remove' });
};

onSettingsOpen(() => {
  void refresh();
  void fillVoices();
});
