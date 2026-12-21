// Speech: voice typing and voice mode (lib/speech.ts, session/composer/dictate.ts and voicemode.ts).

/** Which engine turns speech into text, or replies into speech: the voiceInput and voiceOutput settings. Auto picks
 *  the local one (whisper.cpp, Piper) once it's installed, else the browser's own. */
export enum VoiceEngine {
  Auto = 'auto',
  Browser = 'browser',
  Local = 'local',
}

/** What a message box's voice is doing: its form's `data-voice`. */
export enum VoiceState {
  Listening = 'listening',
  Transcribing = 'transcribing', // a local recording is being turned into text
  Waiting = 'waiting', // voice mode: the message went, the agent is working
  Speaking = 'speaking', // voice mode: reading the reply aloud
}

/** What GET /api/voice answers (internal/voice's State). */
export interface LocalVoices {
  speak: boolean;
  voice?: string;
  typing: boolean;
  model?: string;
  canSpeak: boolean;
  installing: boolean;
  progress?: string;
  error?: string;
}
