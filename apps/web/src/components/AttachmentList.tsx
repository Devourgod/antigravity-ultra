import { Download, FileText } from 'lucide-react';
import type { Attachment } from '../types';
import { withThumb, withToken } from '../api';

export function isImageAttachment(a: Attachment): boolean {
  const mime = (a.mime || '').toLowerCase().split(';')[0].trim();
  if (mime === 'image/png' || mime === 'image/jpeg' || mime === 'image/webp' || mime === 'image/gif') {
    return true;
  }
  return /\.(png|jpe?g|webp|gif)$/i.test(a.name || '');
}

export function formatFileSize(bytes?: number): string {
  if (!bytes || bytes <= 0) return '';
  if (bytes >= 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  if (bytes >= 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${bytes} B`;
}

interface AttachmentListProps {
  attachments: Attachment[];
  onOpenImage: (url: string, name: string) => void;
  align?: 'start' | 'end';
  compact?: boolean;
  className?: string;
}

export function AttachmentList({
  attachments,
  onOpenImage,
  align = 'end',
  compact = false,
  className = 'mb-1.5',
}: AttachmentListProps) {
  if (!attachments || attachments.length === 0) return null;
  const imgCls = compact
    ? 'max-w-[140px] max-h-[100px] rounded-[8px] border border-[#232a34] cursor-zoom-in'
    : 'max-w-[160px] max-h-[120px] rounded-[8px] border border-[#232a34] cursor-zoom-in';

  return (
    <div
      className={`flex gap-1.5 flex-wrap ${align === 'end' ? 'justify-end' : 'justify-start'} ${className}`}
    >
      {attachments.map((a) =>
        isImageAttachment(a) ? (
          <img
            key={a.id}
            src={withThumb(a.url, 480)}
            loading="lazy"
            alt={a.name}
            onClick={() => onOpenImage(withToken(a.url), a.name)}
            className={imgCls}
          />
        ) : (
          <a
            key={a.id}
            href={withToken(a.url)}
            download={a.name}
            title={`下载 ${a.name}`}
            className="inline-flex items-center gap-2 max-w-[240px] px-2.5 py-1.5 rounded-[8px] border border-[#232a34] bg-[#12161c] hover:border-[#7aa7f7]/50 text-[#e6eaf0] text-[12px] transition-colors no-underline"
          >
            <FileText className="w-3.5 h-3.5 text-[#7aa7f7] shrink-0" />
            <span className="truncate font-medium">{a.name}</span>
            {a.size ? (
              <span className="text-[10.5px] text-[#8b95a6] shrink-0">{formatFileSize(a.size)}</span>
            ) : null}
            <Download className="w-3 h-3 text-[#8b95a6] shrink-0" />
          </a>
        ),
      )}
    </div>
  );
}
