import { useState } from 'react';
import { Bell, Play, Volume2, VolumeX, X } from 'lucide-react';
import {
  loadSoundSettings,
  playNotificationSound,
  saveSoundSettings,
  type SoundSettings,
  type SoundStyle,
} from '../sound';

interface SoundModalProps {
  onClose: () => void;
  onChange?: (settings: SoundSettings) => void;
}

const STYLE_OPTIONS: Array<{ id: SoundStyle; label: string; desc: string }> = [
  { id: 'chime', label: '清脆和弦', desc: '明亮三音上行提示' },
  { id: 'bell', label: '风铃清音', desc: '通透高音铃声' },
  { id: 'soft', label: '轻柔木琴', desc: '温和低噪双音' },
];

export function SoundModal({ onClose, onChange }: SoundModalProps) {
  const [settings, setSettings] = useState<SoundSettings>(() => loadSoundSettings());

  const update = (patch: Partial<SoundSettings>, previewKind?: 'completed' | 'attention') => {
    const next = { ...settings, ...patch };
    setSettings(next);
    saveSoundSettings(next);
    onChange?.(next);
    if (previewKind) {
      playNotificationSound(previewKind, { force: true, settingsOverride: next });
    }
  };

  return (
    <div
      className="fixed inset-0 z-50 bg-[#030508]/75 backdrop-blur-sm flex items-center justify-center p-4"
      onClick={onClose}
    >
      <div
        className="w-full max-w-[440px] bg-[#12161c] border border-[#232a34] rounded-[14px] shadow-2xl overflow-hidden"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="px-5 py-4 border-b border-[#232a34] flex items-center justify-between">
          <div className="flex items-center gap-2">
            {settings.enabled ? (
              <Volume2 className="w-4 h-4 text-[#7aa7f7]" />
            ) : (
              <VolumeX className="w-4 h-4 text-[#8b95a6]" />
            )}
            <div>
              <h3 className="text-[14.5px] font-semibold text-[#e6eaf0]">声音提醒设置</h3>
              <p className="text-[11.5px] text-[#8b95a6] mt-0.5">
                仅保存在当前浏览器，不影响其他协作者
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="w-7 h-7 rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23] cursor-pointer"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <div className="p-5 space-y-4">
          {/* Master toggle */}
          <label className="flex items-center justify-between gap-3 p-3 rounded-[10px] border border-[#232a34] bg-[#0c0f13] cursor-pointer">
            <div>
              <div className="text-[13px] font-medium text-[#e6eaf0]">开启声音提醒</div>
              <div className="text-[11.5px] text-[#8b95a6] mt-0.5">
                工作会话结束或需要处理时播放提示音
              </div>
            </div>
            <input
              type="checkbox"
              checked={settings.enabled}
              onChange={(e) => update({ enabled: e.target.checked }, e.target.checked ? 'completed' : undefined)}
              className="w-4 h-4 accent-[#7aa7f7] cursor-pointer"
            />
          </label>

          <div className={settings.enabled ? 'space-y-4' : 'space-y-4 opacity-50 pointer-events-none'}>
            {/* Trigger toggles */}
            <div className="space-y-2">
              <div className="text-[12px] font-medium text-[#98a2b3]">提醒时机</div>
              <label className="flex items-center justify-between gap-2 px-3 py-2 rounded-[8px] border border-[#232a34] bg-[#0c0f13] cursor-pointer">
                <span className="text-[12.5px] text-[#e6eaf0]">会话完成时提醒</span>
                <input
                  type="checkbox"
                  checked={settings.onCompleted}
                  onChange={(e) => update({ onCompleted: e.target.checked })}
                  className="w-3.5 h-3.5 accent-[#7aa7f7] cursor-pointer"
                />
              </label>
              <label className="flex items-center justify-between gap-2 px-3 py-2 rounded-[8px] border border-[#232a34] bg-[#0c0f13] cursor-pointer">
                <span className="text-[12.5px] text-[#e6eaf0]">等待拍板 / 授权 / 异常时提醒</span>
                <input
                  type="checkbox"
                  checked={settings.onAttention}
                  onChange={(e) => update({ onAttention: e.target.checked })}
                  className="w-3.5 h-3.5 accent-[#7aa7f7] cursor-pointer"
                />
              </label>
              <label className="flex items-center justify-between gap-2 px-3 py-2 rounded-[8px] border border-[#232a34] bg-[#0c0f13] cursor-pointer">
                <div>
                  <div className="text-[12.5px] text-[#e6eaf0]">仅在后台标签页时提醒</div>
                  <div className="text-[11px] text-[#8b95a6]">当前正看着本页面时不发声</div>
                </div>
                <input
                  type="checkbox"
                  checked={settings.onlyWhenHidden}
                  onChange={(e) => update({ onlyWhenHidden: e.target.checked })}
                  className="w-3.5 h-3.5 accent-[#7aa7f7] cursor-pointer"
                />
              </label>
            </div>

            {/* Style picker */}
            <div className="space-y-2">
              <div className="text-[12px] font-medium text-[#98a2b3]">提示音风格（点选试听）</div>
              <div className="grid grid-cols-3 gap-2">
                {STYLE_OPTIONS.map((opt) => (
                  <button
                    key={opt.id}
                    type="button"
                    onClick={() => update({ style: opt.id }, 'completed')}
                    className={`p-2.5 rounded-[9px] border text-left transition-colors cursor-pointer ${
                      settings.style === opt.id
                        ? 'bg-[#7aa7f7]/12 border-[#7aa7f7]/55 text-[#e6eaf0]'
                        : 'bg-[#0c0f13] border-[#232a34] text-[#98a2b3] hover:border-[#8b95a6]'
                    }`}
                  >
                    <div className="text-[12px] font-semibold">{opt.label}</div>
                    <div className="text-[10.5px] text-[#8b95a6] mt-0.5">{opt.desc}</div>
                  </button>
                ))}
              </div>
            </div>

            {/* Volume slider */}
            <div className="space-y-1.5">
              <div className="flex items-center justify-between text-[12px]">
                <span className="text-[#98a2b3]">音量</span>
                <span className="font-mono text-[#e6eaf0]">{Math.round(settings.volume * 100)}%</span>
              </div>
              <input
                type="range"
                min={0.1}
                max={1}
                step={0.05}
                value={settings.volume}
                onChange={(e) => update({ volume: Number(e.target.value) })}
                onMouseUp={() => playNotificationSound('completed', { force: true, settingsOverride: settings })}
                onTouchEnd={() => playNotificationSound('completed', { force: true, settingsOverride: settings })}
                className="w-full accent-[#7aa7f7] cursor-pointer"
              />
            </div>

            {/* Preview buttons */}
            <div className="flex items-center gap-2 pt-1">
              <button
                type="button"
                onClick={() => playNotificationSound('completed', { force: true, settingsOverride: settings })}
                className="flex-1 h-[32px] rounded-[7px] border border-[#232a34] bg-[#171c23] hover:border-[#7aa7f7]/50 text-[12px] text-[#e6eaf0] inline-flex items-center justify-center gap-1.5 cursor-pointer"
              >
                <Play className="w-3 h-3 text-[#58c08d]" />
                <span>试听完成音</span>
              </button>
              <button
                type="button"
                onClick={() => playNotificationSound('attention', { force: true, settingsOverride: settings })}
                className="flex-1 h-[32px] rounded-[7px] border border-[#232a34] bg-[#171c23] hover:border-[#7aa7f7]/50 text-[12px] text-[#e6eaf0] inline-flex items-center justify-center gap-1.5 cursor-pointer"
              >
                <Bell className="w-3 h-3 text-[#e2b04a]" />
                <span>试听待处理音</span>
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}
