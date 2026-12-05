export type SoundStyle = 'chime' | 'bell' | 'soft';
export type SoundEventKind = 'completed' | 'attention' | 'error';

export interface SoundSettings {
  enabled: boolean;
  volume: number; // 0.1 - 1.0
  style: SoundStyle;
  onCompleted: boolean;
  onAttention: boolean;
  onlyWhenHidden: boolean;
}

const STORAGE_KEY = 'agu.sound.settings.v1';

const DEFAULT_SETTINGS: SoundSettings = {
  enabled: true,
  volume: 0.65,
  style: 'chime',
  onCompleted: true,
  onAttention: true,
  onlyWhenHidden: false,
};

let audioCtx: AudioContext | null = null;
let unlockBound = false;
let lastPlayedAt = 0;

function getAudioContext(): AudioContext | null {
  if (typeof window === 'undefined') return null;
  const Ctor =
    window.AudioContext ||
    (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
  if (!Ctor) return null;
  if (!audioCtx) {
    try {
      audioCtx = new Ctor();
    } catch {
      return null;
    }
  }
  return audioCtx;
}

/**
 * Unlock Web Audio on the user's first pointer/keyboard interaction so later
 * SSE completion chimes play reliably even if the tab is in the background.
 */
export function initSoundUnlock(): void {
  if (unlockBound || typeof window === 'undefined') return;
  unlockBound = true;
  const unlock = () => {
    const ctx = getAudioContext();
    if (ctx && ctx.state === 'suspended') {
      void ctx.resume().catch(() => {});
    }
    if (ctx && ctx.state === 'running') {
      window.removeEventListener('pointerdown', unlock, true);
      window.removeEventListener('keydown', unlock, true);
    }
  };
  window.addEventListener('pointerdown', unlock, true);
  window.addEventListener('keydown', unlock, true);
}

export function loadSoundSettings(): SoundSettings {
  if (typeof window === 'undefined') return { ...DEFAULT_SETTINGS };
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (!raw) return { ...DEFAULT_SETTINGS };
    const parsed = JSON.parse(raw) as Partial<SoundSettings>;
    const style: SoundStyle =
      parsed.style === 'bell' || parsed.style === 'soft' || parsed.style === 'chime'
        ? parsed.style
        : DEFAULT_SETTINGS.style;
    const volume =
      typeof parsed.volume === 'number' && Number.isFinite(parsed.volume)
        ? Math.min(1, Math.max(0.1, parsed.volume))
        : DEFAULT_SETTINGS.volume;
    return {
      enabled: typeof parsed.enabled === 'boolean' ? parsed.enabled : DEFAULT_SETTINGS.enabled,
      volume,
      style,
      onCompleted:
        typeof parsed.onCompleted === 'boolean' ? parsed.onCompleted : DEFAULT_SETTINGS.onCompleted,
      onAttention:
        typeof parsed.onAttention === 'boolean' ? parsed.onAttention : DEFAULT_SETTINGS.onAttention,
      onlyWhenHidden:
        typeof parsed.onlyWhenHidden === 'boolean'
          ? parsed.onlyWhenHidden
          : DEFAULT_SETTINGS.onlyWhenHidden,
    };
  } catch {
    return { ...DEFAULT_SETTINGS };
  }
}

export function saveSoundSettings(next: SoundSettings): void {
  if (typeof window === 'undefined') return;
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(next));
  } catch {
    // ignore storage quota errors
  }
}

interface NoteSpec {
  freq: number;
  start: number;
  dur: number;
  type: OscillatorType;
  gain?: number;
}

function notesFor(style: SoundStyle, kind: SoundEventKind): NoteSpec[] {
  if (kind === 'error') {
    if (style === 'bell') {
      return [
        { freq: 440, start: 0, dur: 0.2, type: 'sine', gain: 0.9 },
        { freq: 349.23, start: 0.14, dur: 0.3, type: 'sine', gain: 0.85 },
      ];
    }
    return [
      { freq: 329.63, start: 0, dur: 0.16, type: 'triangle', gain: 0.9 },
      { freq: 261.63, start: 0.14, dur: 0.28, type: 'triangle', gain: 0.85 },
    ];
  }

  if (kind === 'attention') {
    if (style === 'bell') {
      return [
        { freq: 659.25, start: 0, dur: 0.22, type: 'sine', gain: 0.85 },
        { freq: 880, start: 0.12, dur: 0.34, type: 'sine', gain: 0.9 },
      ];
    }
    if (style === 'soft') {
      return [
        { freq: 440, start: 0, dur: 0.18, type: 'sine', gain: 0.8 },
        { freq: 587.33, start: 0.12, dur: 0.28, type: 'sine', gain: 0.85 },
      ];
    }
    return [
      { freq: 587.33, start: 0, dur: 0.18, type: 'triangle', gain: 0.8 },
      { freq: 880, start: 0.11, dur: 0.3, type: 'sine', gain: 0.9 },
    ];
  }

  // completed
  if (style === 'bell') {
    return [
      { freq: 783.99, start: 0, dur: 0.22, type: 'sine', gain: 0.75 },
      { freq: 987.77, start: 0.1, dur: 0.24, type: 'sine', gain: 0.8 },
      { freq: 1174.66, start: 0.2, dur: 0.42, type: 'sine', gain: 0.85 },
    ];
  }
  if (style === 'soft') {
    return [
      { freq: 392.0, start: 0, dur: 0.2, type: 'sine', gain: 0.85 },
      { freq: 523.25, start: 0.11, dur: 0.36, type: 'sine', gain: 0.9 },
    ];
  }
  // chime (default): warm ascending C5 -> E5 -> G5
  return [
    { freq: 523.25, start: 0, dur: 0.18, type: 'sine', gain: 0.8 },
    { freq: 659.25, start: 0.09, dur: 0.2, type: 'sine', gain: 0.85 },
    { freq: 783.99, start: 0.18, dur: 0.38, type: 'triangle', gain: 0.75 },
  ];
}

export function playNotificationSound(
  kind: SoundEventKind,
  opts?: { force?: boolean; settingsOverride?: SoundSettings },
): void {
  const settings = opts?.settingsOverride || loadSoundSettings();
  const force = Boolean(opts?.force);

  if (!force) {
    if (!settings.enabled) return;
    if (kind === 'completed' && !settings.onCompleted) return;
    if ((kind === 'attention' || kind === 'error') && !settings.onAttention) return;
    if (settings.onlyWhenHidden && typeof document !== 'undefined' && !document.hidden) {
      return;
    }
    const now = Date.now();
    if (now - lastPlayedAt < 1000) return;
    lastPlayedAt = now;
  }

  const ctx = getAudioContext();
  if (!ctx) return;

  const trigger = () => {
    const now = ctx.currentTime + 0.01;
    const masterGain = Math.min(0.45, Math.max(0.03, settings.volume * 0.38));
    const notes = notesFor(settings.style, kind);
    for (const n of notes) {
      const osc = ctx.createOscillator();
      const gain = ctx.createGain();
      osc.type = n.type;
      osc.frequency.setValueAtTime(n.freq, now + n.start);

      const peak = masterGain * (n.gain ?? 1);
      gain.gain.setValueAtTime(0.0001, now + n.start);
      gain.gain.linearRampToValueAtTime(peak, now + n.start + 0.014);
      gain.gain.exponentialRampToValueAtTime(0.0001, now + n.start + n.dur);

      osc.connect(gain);
      gain.connect(ctx.destination);
      osc.start(now + n.start);
      osc.stop(now + n.start + n.dur + 0.03);
    }
  };

  if (ctx.state === 'suspended') {
    void ctx
      .resume()
      .then(trigger)
      .catch(() => {});
  } else {
    trigger();
  }
}
