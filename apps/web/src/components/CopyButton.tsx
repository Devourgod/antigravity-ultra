import { useState } from 'react';
import { Check, Copy } from 'lucide-react';

async function copyTextSafe(text: string): Promise<boolean> {
  if (!text) return false;
  if (navigator.clipboard && window.isSecureContext) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // fall through to textarea fallback
    }
  }
  try {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.left = '-9999px';
    ta.style.top = '-9999px';
    ta.setAttribute('readonly', '');
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand('copy');
    document.body.removeChild(ta);
    return ok;
  } catch {
    return false;
  }
}

export function CopyButton({
  text,
  label,
  title = '复制内容',
  className = '',
}: {
  text: string;
  label?: string;
  title?: string;
  className?: string;
}) {
  const [copied, setCopied] = useState(false);

  const handleCopy = async (e: React.MouseEvent) => {
    e.stopPropagation();
    const ok = await copyTextSafe(text);
    if (ok) {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    }
  };

  return (
    <button
      type="button"
      onClick={(e) => void handleCopy(e)}
      title={copied ? '已复制到剪贴板' : title}
      className={`inline-flex items-center gap-1 px-1.5 py-0.5 rounded-[6px] text-[11px] transition-colors cursor-pointer ${
        copied
          ? 'text-[#58c08d] bg-[#58c08d]/10'
          : 'text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23]'
      } ${className}`}
    >
      {copied ? <Check className="w-3 h-3 shrink-0" /> : <Copy className="w-3 h-3 shrink-0" />}
      {label !== undefined ? <span>{copied ? '已复制' : label}</span> : copied ? <span>已复制</span> : null}
    </button>
  );
}
