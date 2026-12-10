import { useEffect, useMemo, useRef, useState } from 'react';
import { Check, ChevronDown, ChevronLeft, ChevronRight, RotateCcw } from 'lucide-react';
import type { ModelOption } from '../types';

export interface ModelTierOption {
  id: string;
  tierLabel: string;
  rawName: string;
}

export interface ModelFamilyGroup {
  family: string;
  isEffortGroup: boolean;
  tiers: ModelTierOption[];
}

const EFFORT_ORDER: Record<string, number> = {
  low: 0,
  medium: 1,
  high: 2,
  xhigh: 3,
  'extra high': 3,
  max: 4,
};

function normalizeTierLabel(raw: string): string {
  const low = raw.trim().toLowerCase();
  if (low === 'max') return 'Max';
  if (low === 'xhigh' || low === 'extra high') return 'Extra High';
  if (low === 'high') return 'High';
  if (low === 'medium') return 'Medium';
  if (low === 'low') return 'Low';
  return raw.trim();
}

function parseModelParts(opt: ModelOption): { family: string; tierLabel: string } {
  const name = (opt.name || opt.id).trim();
  const m = name.match(/^(.+?)\s*\(([^)]+)\)\s*$/);
  if (m) {
    return { family: m[1].trim(), tierLabel: normalizeTierLabel(m[2]) };
  }
  // Fallback parse from ID like gemini-4-neon-xhigh or opus:max
  const idLow = opt.id.toLowerCase();
  for (const [suffix, label] of [
    [':max', 'Max'],
    [':xhigh', 'Extra High'],
    [':high', 'High'],
    [':medium', 'Medium'],
    [':low', 'Low'],
    ['-max', 'Max'],
    ['-xhigh', 'Extra High'],
    ['-high', 'High'],
    ['-medium', 'Medium'],
    ['-low', 'Low'],
  ] as const) {
    if (idLow.endsWith(suffix)) {
      const fam = opt.id
        .slice(0, -suffix.length)
        .replace(/-/g, ' ')
        .replace(/\b\w/g, (c) => c.toUpperCase());
      return { family: fam, tierLabel: label };
    }
  }
  return { family: name, tierLabel: '' };
}

export function groupModelOptions(models: ModelOption[]): ModelFamilyGroup[] {
  const byFamily = new Map<string, ModelTierOption[]>();
  const familyOrder: string[] = [];
  for (const opt of models) {
    if (!opt.id) continue;
    const { family, tierLabel } = parseModelParts(opt);
    if (!byFamily.has(family)) {
      byFamily.set(family, []);
      familyOrder.push(family);
    }
    const list = byFamily.get(family)!;
    if (!list.some((x) => x.id === opt.id)) {
      list.push({ id: opt.id, tierLabel, rawName: opt.name || opt.id });
    }
  }

  return familyOrder.map((family) => {
    const tiers = byFamily.get(family) || [];
    const isEffortGroup =
      tiers.length > 0 && tiers.every((t) => t.tierLabel.toLowerCase() in EFFORT_ORDER);
    if (isEffortGroup) {
      tiers.sort(
        (a, b) =>
          (EFFORT_ORDER[a.tierLabel.toLowerCase()] ?? 99) -
          (EFFORT_ORDER[b.tierLabel.toLowerCase()] ?? 99),
      );
    }
    return { family, isEffortGroup, tiers };
  });
}

export function formatModelParts(
  modelId: string,
  models: ModelOption[],
): { family: string; tierLabel: string } {
  const found = models.find((m) => m.id === modelId);
  if (found) return parseModelParts(found);
  if (!modelId) return { family: '默认模型', tierLabel: '' };
  return parseModelParts({ id: modelId, name: modelId });
}

interface ModelPickerProps {
  value: string; // session override model ID ('' means follow system default)
  defaultModel: string; // system default cliModel
  models: ModelOption[];
  disabled?: boolean;
  onChange: (modelId: string) => Promise<void> | void;
}

export function ModelPicker({
  value,
  defaultModel,
  models,
  disabled = false,
  onChange,
}: ModelPickerProps) {
  const [open, setOpen] = useState(false);
  const [saving, setSaving] = useState(false);
  const [hoveredFamily, setHoveredFamily] = useState<string | null>(null);
  const [mobileFamily, setMobileFamily] = useState<string | null>(null);
  const [popoverPos, setPopoverPos] = useState<{
    left: number;
    top?: number;
    bottom?: number;
    flipSubLeft: boolean;
  } | null>(null);
  const rootRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);

  const normalizedValue = value && value !== 'agy-default' ? value : '';
  const effectiveModelId = normalizedValue || defaultModel;
  const isOverridden = Boolean(normalizedValue && normalizedValue !== defaultModel);

  const groups = useMemo(() => {
    const base = [...models];
    if (effectiveModelId && !base.some((m) => m.id === effectiveModelId)) {
      base.unshift({ id: effectiveModelId, name: effectiveModelId });
    }
    return groupModelOptions(base);
  }, [models, effectiveModelId]);

  const currentParts = useMemo(
    () => formatModelParts(effectiveModelId, models),
    [effectiveModelId, models],
  );
  const defaultParts = useMemo(
    () => formatModelParts(defaultModel, models),
    [defaultModel, models],
  );

  useEffect(() => {
    if (!open) {
      setHoveredFamily(null);
      setMobileFamily(null);
      setPopoverPos(null);
      return;
    }
    setHoveredFamily(currentParts.family);
    const updatePos = () => {
      const rect = triggerRef.current?.getBoundingClientRect();
      if (!rect) return;
      const mainW = 272;
      const subW = 178;
      const vw = window.innerWidth;
      const vh = window.innerHeight;
      const openDown = rect.top < 320 && vh - rect.bottom > rect.top;
      const verticalPos = openDown
        ? { top: Math.min(vh - 60, rect.bottom + 8) }
        : { bottom: Math.max(12, vh - rect.top + 8) };
      // Prefer placing main menu aligned to trigger left with submenu on the right;
      // if there isn't room for both on the right, flip submenu to the left or clamp left.
      const fitsRight = rect.left + mainW + subW <= vw - 12;
      if (fitsRight) {
        setPopoverPos({ left: Math.max(12, rect.left), ...verticalPos, flipSubLeft: false });
      } else {
        const clampedLeft = Math.max(12, Math.min(rect.left, vw - mainW - 12));
        const fitsSubLeft = clampedLeft - subW >= 12;
        if (fitsSubLeft) {
          setPopoverPos({ left: clampedLeft - subW, ...verticalPos, flipSubLeft: true });
        } else {
          setPopoverPos({
            left: Math.max(12, vw - mainW - subW - 12),
            ...verticalPos,
            flipSubLeft: false,
          });
        }
      }
    };
    updatePos();
    const onOutside = (e: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation();
        setOpen(false);
      }
    };
    window.addEventListener('resize', updatePos);
    document.addEventListener('mousedown', onOutside);
    window.addEventListener('keydown', onKey, true);
    return () => {
      window.removeEventListener('resize', updatePos);
      document.removeEventListener('mousedown', onOutside);
      window.removeEventListener('keydown', onKey, true);
    };
  }, [open, currentParts.family]);

  // Support Antigravity's Ctrl+/ shortcut to toggle model picker
  useEffect(() => {
    if (disabled) return;
    const onShortcut = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key === '/') {
        e.preventDefault();
        setOpen((v) => !v);
      }
    };
    window.addEventListener('keydown', onShortcut);
    return () => window.removeEventListener('keydown', onShortcut);
  }, [disabled]);

  const selectModel = async (nextModelId: string) => {
    if (disabled || saving) return;
    setOpen(false);
    if (nextModelId === normalizedValue || (!nextModelId && !normalizedValue)) return;
    setSaving(true);
    try {
      await onChange(nextModelId);
    } finally {
      setSaving(false);
    }
  };

  const activeDesktopGroup =
    groups.find((g) => g.family === hoveredFamily) ||
    groups.find((g) => g.family === currentParts.family) ||
    groups[0];

  const activeMobileGroup = groups.find((g) => g.family === mobileFamily);

  const familyPreviewTier = (g: ModelFamilyGroup): string => {
    const activeInGroup = g.tiers.find((t) => t.id === effectiveModelId);
    if (activeInGroup) return activeInGroup.tierLabel;
    const med = g.tiers.find((t) => t.tierLabel === 'Medium');
    if (med) return med.tierLabel;
    return g.tiers[0]?.tierLabel || '';
  };

  return (
    <div ref={rootRef} className="relative flex items-center min-w-0 max-w-full">
      <button
        ref={triggerRef}
        type="button"
        disabled={disabled || saving}
        onClick={() => setOpen((v) => !v)}
        title={
          isOverridden
            ? `本会话独立指定模型：${currentParts.family}${currentParts.tierLabel ? ` (${currentParts.tierLabel})` : ''}（Ctrl+/ 切换）`
            : `切换本会话模型（当前跟随默认，Ctrl+/）`
        }
        className={`inline-flex items-center gap-1.5 min-w-0 max-w-full px-2 py-0.5 rounded-[7px] text-[11.5px] whitespace-nowrap transition-colors cursor-pointer disabled:opacity-50 disabled:cursor-default ${
          open
            ? 'bg-[#1b222c] text-[#e6eaf0]'
            : 'hover:bg-[#171c23] text-[#cfd6e2] hover:text-[#eef3fa]'
        }`}
      >
        <span className="font-medium truncate">{currentParts.family}</span>
        {currentParts.tierLabel && (
          <span className={isOverridden ? 'text-[#7aa7f7] shrink-0' : 'text-[#8b95a6] shrink-0'}>
            {currentParts.tierLabel}
          </span>
        )}
        <ChevronDown
          className={`w-3 h-3 text-[#8b95a6] shrink-0 transition-transform ${open ? 'rotate-180' : ''}`}
        />
      </button>

      {open && (
        <>
          {/* Desktop 2-level Antigravity-style popover (fixed to viewport so overflow-hidden never clips) */}
          <div
            style={
              popoverPos
                ? {
                    left: `${popoverPos.left}px`,
                    ...(popoverPos.top !== undefined ? { top: `${popoverPos.top}px` } : {}),
                    ...(popoverPos.bottom !== undefined ? { bottom: `${popoverPos.bottom}px` } : {}),
                  }
                : undefined
            }
            className={`hidden sm:flex ${
              popoverPos?.top !== undefined ? 'items-start' : 'items-end'
            } gap-1.5 fixed z-[70] ${
              popoverPos?.flipSubLeft ? 'flex-row-reverse' : 'flex-row'
            }`}
          >
            <div className="w-[272px] rounded-[12px] border border-[#2a3340] bg-[#14181f]/98 backdrop-blur-md shadow-[0_18px_48px_rgba(0,0,0,0.65)] py-1.5 text-[12.5px]">
              <div className="px-3 py-1.5 text-[11px] font-medium text-[#8b95a6] flex items-center justify-between">
                <span>Model</span>
                {isOverridden && (
                  <button
                    type="button"
                    onClick={() => void selectModel('')}
                    className="inline-flex items-center gap-1 text-[10.5px] text-[#7aa7f7] hover:underline cursor-pointer"
                  >
                    <RotateCcw className="w-2.5 h-2.5" />
                    <span>跟随默认</span>
                  </button>
                )}
              </div>
              <div className="max-h-[300px] overflow-y-auto px-1">
                {groups.map((g) => {
                  const isCurrentFamily = g.tiers.some((t) => t.id === effectiveModelId);
                  const isFocused = activeDesktopGroup?.family === g.family;
                  const singleTier = g.tiers.length === 1;
                  const preview = familyPreviewTier(g);
                  return (
                    <button
                      key={g.family}
                      type="button"
                      onMouseEnter={() => setHoveredFamily(g.family)}
                      onFocus={() => setHoveredFamily(g.family)}
                      onClick={() => {
                        if (singleTier) {
                          void selectModel(g.tiers[0].id);
                        } else {
                          setHoveredFamily(g.family);
                        }
                      }}
                      className={`w-full px-2.5 py-2 rounded-[8px] flex items-center gap-2 text-left transition-colors cursor-pointer ${
                        isFocused
                          ? 'bg-[#212936] text-[#eef3fa]'
                          : 'text-[#cfd6e2] hover:bg-[#1a2029]'
                      }`}
                    >
                      <span className="font-medium truncate">{g.family}</span>
                      {preview && (
                        <span className="text-[11.5px] text-[#8b95a6] truncate">{preview}</span>
                      )}
                      <span className="ml-auto inline-flex items-center gap-1.5 shrink-0">
                        {isCurrentFamily && <Check className="w-3.5 h-3.5 text-[#7aa7f7]" />}
                        {!singleTier && <ChevronRight className="w-3.5 h-3.5 text-[#8b95a6]" />}
                      </span>
                    </button>
                  );
                })}
              </div>
            </div>

            {/* Side submenu: Thinking effort / variant */}
            {activeDesktopGroup && activeDesktopGroup.tiers.length > 1 && (
              <div className="w-[172px] rounded-[12px] border border-[#2a3340] bg-[#14181f]/98 backdrop-blur-md shadow-[0_18px_48px_rgba(0,0,0,0.65)] py-1.5 text-[12.5px]">
                <div className="px-3 py-1.5 text-[11px] font-medium text-[#8b95a6]">
                  {activeDesktopGroup.isEffortGroup ? 'Thinking effort' : 'Variant'}
                </div>
                <div className="px-1">
                  {activeDesktopGroup.tiers.map((t) => {
                    const selected = t.id === effectiveModelId;
                    return (
                      <button
                        key={t.id}
                        type="button"
                        onClick={() => void selectModel(t.id)}
                        className={`w-full px-2.5 py-2 rounded-[8px] flex items-center justify-between text-left transition-colors cursor-pointer ${
                          selected
                            ? 'bg-[#212936] text-[#eef3fa] font-medium'
                            : 'text-[#cfd6e2] hover:bg-[#1a2029]'
                        }`}
                      >
                        <span>{t.tierLabel || t.rawName}</span>
                        {selected && <Check className="w-3.5 h-3.5 text-[#7aa7f7] shrink-0" />}
                      </button>
                    );
                  })}
                </div>
              </div>
            )}
          </div>

          {/* Mobile 2-level bottom sheet (drill-down matching Antigravity mobile screenshots) */}
          <div className="sm:hidden fixed inset-0 z-50 flex flex-col justify-end">
            <div className="fixed inset-0 bg-[#030508]/65" onClick={() => setOpen(false)} />
            <div className="relative z-10 rounded-t-[16px] border-t border-[#2a3340] bg-[#12161c] pb-5 pt-2.5 px-3 shadow-2xl max-h-[75vh] flex flex-col">
              <div className="w-10 h-1 rounded-full bg-[#344050] mx-auto mb-3 shrink-0" />
              {!activeMobileGroup ? (
                <>
                  <div className="px-2 pb-2 flex items-center justify-between text-[12.5px] text-[#8b95a6]">
                    <span className="font-medium">Model</span>
                    {isOverridden && (
                      <button
                        type="button"
                        onClick={() => void selectModel('')}
                        className="text-[11.5px] text-[#7aa7f7] cursor-pointer"
                      >
                        恢复默认 ({defaultParts.family} {defaultParts.tierLabel})
                      </button>
                    )}
                  </div>
                  <div className="overflow-y-auto space-y-0.5">
                    {groups.map((g) => {
                      const isCurrentFamily = g.tiers.some((t) => t.id === effectiveModelId);
                      const singleTier = g.tiers.length === 1;
                      const preview = familyPreviewTier(g);
                      return (
                        <button
                          key={g.family}
                          type="button"
                          onClick={() => {
                            if (singleTier) {
                              void selectModel(g.tiers[0].id);
                            } else {
                              setMobileFamily(g.family);
                            }
                          }}
                          className="w-full px-3 py-3 rounded-[10px] flex items-center gap-2 text-left active:bg-[#1e2630] text-[14px]"
                        >
                          <span className="font-medium text-[#eef3fa]">{g.family}</span>
                          {preview && <span className="text-[#8b95a6] text-[13px]">{preview}</span>}
                          <span className="ml-auto inline-flex items-center gap-2 shrink-0">
                            {isCurrentFamily && <Check className="w-4 h-4 text-[#7aa7f7]" />}
                            {!singleTier && <ChevronRight className="w-4 h-4 text-[#8b95a6]" />}
                          </span>
                        </button>
                      );
                    })}
                  </div>
                </>
              ) : (
                <>
                  <button
                    type="button"
                    onClick={() => setMobileFamily(null)}
                    className="px-1 pb-2.5 flex items-center gap-1.5 text-[14.5px] font-semibold text-[#eef3fa] border-b border-[#232a34] mb-2"
                  >
                    <ChevronLeft className="w-4 h-4 text-[#8b95a6]" />
                    <span>{activeMobileGroup.family}</span>
                  </button>
                  <div className="px-2 pb-1.5 text-[12px] text-[#8b95a6]">
                    {activeMobileGroup.isEffortGroup ? 'Thinking effort' : 'Variant'}
                  </div>
                  <div className="overflow-y-auto space-y-0.5">
                    {activeMobileGroup.tiers.map((t) => {
                      const selected = t.id === effectiveModelId;
                      return (
                        <button
                          key={t.id}
                          type="button"
                          onClick={() => void selectModel(t.id)}
                          className="w-full px-3 py-3 rounded-[10px] flex items-center justify-between text-left active:bg-[#1e2630] text-[14px]"
                        >
                          <span className={selected ? 'text-[#eef3fa] font-semibold' : 'text-[#cfd6e2]'}>
                            {t.tierLabel || t.rawName}
                          </span>
                          {selected && <Check className="w-4 h-4 text-[#7aa7f7]" />}
                        </button>
                      );
                    })}
                  </div>
                </>
              )}
            </div>
          </div>
        </>
      )}
    </div>
  );
}
