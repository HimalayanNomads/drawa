// Speech: voice typing and voice mode (lib/speech.ts, session/composer/dictate.ts and voicemode.ts).

/** Which engine turns speech into text, or replies into speech: the voiceInput and voiceOutput settings. Auto picks
 *  the local one (whisper.cpp; Piper or Kokoro) once it's installed, else the browser's own. */
export enum VoiceEngine {
  Auto = 'auto',
  Browser = 'browser',
  Local = 'local',
}

/** What a message box's voice is doing: its form's `data-voice`. */
export enum VoiceState {
  Downloading = 'downloading', // the browser's speech pack, before the first listening
  Listening = 'listening',
  Transcribing = 'transcribing', // a local recording is being turned into text
  Waiting = 'waiting', // voice mode: the message went, the agent is working
  Speaking = 'speaking', // voice mode: reading the reply aloud
}

/** What GET /api/voice answers (internal/voice's State). */
export interface LocalVoices {
  speak: boolean;
  voices?: { id: string; name: string }[]; // the installed voices to choose from
  speech?: string; // what this computer can install for spoken replies, "Kokoro, about 325MB"; none when it can't
  typing: boolean;
  model?: string;
  installing: boolean;
  progress?: string;
  percent?: number; // of the step in `progress`, when it says
  error?: string;
}
