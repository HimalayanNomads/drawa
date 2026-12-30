// Settings › Voice: which engine types and which reads replies and in which voice (saved in your settings
// file; a browser voice, in this browser), and installing or removing the local voices (internal/voice) from here.
import { type LocalVoices, VoiceEngine } from '../types/voice';
import { post } from './api';
import { $, confirmBox, copyButton, toast } from './dom';
import { onPrefs, prefs, setPrefs } from './prefs';
import { enhance } from './select';
import { onSettingsOpen } from './settings';
import { browserVoice, browserVoices, localVoices, setBrowserVoice, speak, speaksLocally } from './speech';

const options = (select: HTMLSelectElement, list: [string, string][]) =>
  select.replaceChildren(
    ...list.map(([value, text]) => Object.assign(document.createElement('option'), { value, text })),
  );

const input = $<HTMLSelectElement>('#voice-input'),
  output = $<HTMLSelectElement>('#voice-output'),
  voiceName = $<HTMLSelectElement>('#voice-name'),
  voiceNote = $('#voice-name-note'),
  readAloud = $<HTMLSelectElement>('#read-aloud'),
  bargeIn = $<HTMLSelectElement>('#barge-in'),
  model = $<HTMLSelectElement>('#voice-model'),
  installSpeak = $<HTMLButtonElement>('#voice-install-speak'),
  installTyping = $<HTMLButtonElement>('#voice-install-typing'),
  remove = $<HTMLButtonElement>('#voice-remove'),
  speakStatus = $('#voice-speak-status'),
  typingStatus = $('#voice-typing-status'),
  progress = $('#voice-progress'),
  bar = $<HTMLProgressElement>('#voice-bar'),
  terminal = $('#voice-command');
terminal.after(copyButton(() => terminal.textContent ?? '', 'Copy the command'));

options(input, [
  [VoiceEngine.Auto, 'Auto'],
  [VoiceEngine.Local, 'Local (whisper.cpp)'],
  [VoiceEngine.Browser, 'Browser'],
]);
options(output, [
  [VoiceEngine.Auto, 'Auto'],
  [VoiceEngine.Local, 'Local'],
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
output.onchange = () => {
  void setPrefs({ voiceOutput: output.value as VoiceEngine });
  void fillVoices();
};
readAloud.onchange = () => setPrefs({ readAloud: readAloud.value as 'voice' | 'always' });
bargeIn.onchange = () => setPrefs({ voiceBargeIn: bargeIn.value as 'on' | 'off' });
voiceName.onchange = async () => {
  if (await speaksLocally()) void setPrefs({ voiceName: voiceName.value });
  else setBrowserVoice(voiceName.value);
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

/** List the voices of what reads replies: the installed ones, or the browser's, this computer's own first (they work
 *  offline). */
async function fillVoices() {
  const local = await speaksLocally();
  voiceNote.textContent = local ? 'Pick one to hear it' : 'The browser’s. Kept in this browser';
  if (local) {
    const voices = (await localVoices()).voices ?? [];
    options(
      voiceName,
      voices.map(voice => [voice.id, voice.name]),
    );
    voiceName.value = voices.some(voice => voice.id === prefs().voiceName) ? prefs().voiceName : voices[0]?.id;
    return;
  }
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
    ? `Installed: ${state.speech?.split(',')[0] ?? ''}`
    : state.speech
      ? `For spoken replies: ${state.speech}`
      : 'None for this computer: the browser’s voices read replies';
  typingStatus.textContent = state.typing
    ? `Installed: ${state.model}`
    : 'Private voice typing in any browser, no live words';
  installSpeak.disabled = state.installing || !state.speech || state.speak;
  installSpeak.textContent = state.speak ? 'Installed' : 'Install';
  installTyping.disabled = state.installing;
  installTyping.textContent = state.typing && state.model === model.value ? 'Installed' : 'Install';
  if (state.typing && state.model === model.value) installTyping.disabled = true;
  remove.disabled = state.installing || !(state.speak || state.typing);
  progress.hidden = !state.installing && !state.error;
  const step = (state.progress ?? 'Working').replace(/: \d+%$/, ''); // the terminal's percentage goes up in tens
  progress.textContent = state.installing
    ? `${step}\u2026${state.percent ? ` ${state.percent}%` : ''}`
    : (state.error ?? '');
  bar.hidden = !state.installing;
  if (state.percent) bar.value = state.percent;
  else bar.removeAttribute('value'); // no number for this step: the bar moves back and forth
  terminal.textContent = `drawa --voices-install --typing${model.value === 'tiny.en' ? ' --tiny' : ''}`;
  progress.classList.toggle('err', !state.installing && !!state.error);
  clearTimeout(polling);
  if (state.installing) polling = window.setTimeout(refresh, 1000);
  else void fillVoices();
}
const refresh = async () => show(await localVoices(true));
model.addEventListener('change', () => void refresh());

/** Ask the server to install or remove, and show how that went. */
async function act(body: object) {
  try {
    await post('voice', body);
  } catch (e) {
    toast(`Local voices: ${(e as Error).message}`);
  }
  void refresh(); // asked again rather than taken from the answer, so voice mode hears of it too
}
installSpeak.onclick = () => act({ op: 'install', speak: true });
installTyping.onclick = () => act({ op: 'install', typing: true, model: model.value });
remove.onclick = async () => {
  if (
    await confirmBox(
      'Remove local voices?',
      'This deletes the voices, whisper.cpp and its model from ~/.drawa/voices. The browser’s own speech still works.',
      'Remove',
    )
  )
    act({ op: 'remove' });
};

onSettingsOpen(() => {
  void refresh();
  void fillVoices();
});
