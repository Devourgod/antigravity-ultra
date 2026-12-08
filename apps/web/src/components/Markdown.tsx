import { useMemo } from 'react';
import { marked } from 'marked';
import DOMPurify from 'dompurify';
import { withToken } from '../api';

marked.setOptions({
  gfm: true,
  breaks: true,
});

interface MarkdownThreadRef {
  id: string;
  title: string;
  status?: string;
  resolution?: string;
}

interface MarkdownArtifactRef {
  id: string;
  name: string;
  kind: string;
}

interface MarkdownProps {
  content: string;
  className?: string;
  live?: boolean;
  projectId?: string;
  threadId?: string;
  basePath?: string;
  threads?: MarkdownThreadRef[];
  artifacts?: MarkdownArtifactRef[];
  onOpenFile?: (path: string) => void;
  onOpenImage?: (url: string, name: string) => void;
  onOpenUrl?: (url: string, title?: string) => void;
  onOpenThread?: (threadId: string) => void;
  onOpenArtifactById?: (artifactId: string) => void;
}

const IMAGE_EXT_RE = /\.(png|jpe?g|webp|gif|svg|bmp|ico|avif)$/i;

const FILE_EXT_RE =
  /\.(md|markdown|html|htm|png|jpe?g|webp|gif|svg|bmp|ico|avif|go|ts|tsx|js|jsx|cjs|mjs|css|json|yaml|yml|sql|py|txt|sh|ps1|bat)$/i;

const PLAIN_FILE_RE =
  /((?:[\w.\-\u4e00-\u9fa5]+\/)*[\w.\-\u4e00-\u9fa5]+\.(?:md|markdown|html|htm|png|jpe?g|webp|gif|svg|bmp|ico|avif|js|cjs|mjs|ts|tsx|jsx|json|css|go|py|txt|yml|yaml|sql|sh|ps1|bat))/gi;

function linkClassForPath(path: string): string {
  const clean = path.trim().replace(/[?#].*$/, '');
  if (/\.(html|htm)$/i.test(clean)) return 'agu-web-mention';
  if (IMAGE_EXT_RE.test(clean)) return 'agu-img-mention';
  return 'agu-file-link';
}

function escapeRegExp(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function escapeHTML(s: string): string {
  return s.replace(
    /[&<>"']/g,
    (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c] || c),
  );
}

function isLikelyFilePath(text: string): boolean {
  const t = text.trim();
  if (!t || t.length > 240 || t.includes('\n')) return false;
  if (/^https?:\/\//i.test(t)) return false;
  return FILE_EXT_RE.test(t);
}

function buildProjectImageURL(
  rawSrc: string,
  projectId?: string,
  threadId?: string,
  basePath?: string,
  thumbWidth?: number,
): string | null {
  const s = rawSrc.trim();
  if (!s) return null;
  if (s.startsWith('/api/artifacts/')) {
    return withToken(s);
  }
  if (!projectId) return null;
  if (/^(https?:|data:|blob:|\/api\/|\/p\/|\/w\/|\/b\/|\/g\/)/i.test(s)) return null;
  let decoded = s;
  try {
    decoded = decodeURIComponent(s);
  } catch {
    // keep raw if malformed percent-encoding
  }
  const clean = decoded.replace(/[?#].*$/, '');
  if (!clean) return null;
  const q = new URLSearchParams({ path: clean });
  if (threadId) q.set('thread', threadId);
  if (basePath) q.set('from', basePath);
  if (thumbWidth && thumbWidth > 0 && !/\.svg$/i.test(clean)) {
    q.set('w', String(thumbWidth));
  }
  return withToken(`/api/projects/${projectId}/file/raw?${q.toString()}`);
}

// Enhance sanitized HTML so inline artifact links (`agu-artifact://`), web previews (`/p/`, `/w/`),
// local Markdown images (`![alt](...)`), inline `file.md`, bold **file.md**, and plain-text file paths
// all render as crisp inline media or clickable links.
function linkifyHTML(
  sanitizedHTML: string,
  enableFiles: boolean,
  artifactById: Map<string, MarkdownArtifactRef>,
  projectId?: string,
  threadId?: string,
  basePath?: string,
): string {
  if (!sanitizedHTML || typeof document === 'undefined') {
    return sanitizedHTML;
  }
  const tpl = document.createElement('template');
  tpl.innerHTML = sanitizedHTML;

  // -1. Rewrite local / relative / file:// <img> sources to the project raw-file API so Markdown images render inline!
  tpl.content.querySelectorAll('img').forEach((img) => {
    const rawSrc = (img.getAttribute('src') || '').trim();
    if (!rawSrc) return;
    const thumbUrl = buildProjectImageURL(rawSrc, projectId, threadId, basePath, 720);
    const fullUrl = buildProjectImageURL(rawSrc, projectId, threadId, basePath);
    if (thumbUrl) {
      img.setAttribute('src', thumbUrl);
      if (fullUrl) img.setAttribute('data-full-src', fullUrl);
      img.setAttribute('data-orig-src', rawSrc);
    }
    img.classList.add('agu-md-img');
    img.setAttribute('loading', 'lazy');
    if (!img.getAttribute('title')) {
      img.setAttribute('title', '点击查看大图');
    }
  });

  // 0. Style explicit artifact, file://, and preview anchors
  tpl.content.querySelectorAll('a').forEach((a) => {
    const href = (a.getAttribute('href') || '').trim();
    if (href.startsWith('agu-artifact://')) {
      const aid = href.slice('agu-artifact://'.length);
      const meta = artifactById.get(aid);
      a.setAttribute('data-artifact-id', aid);
      a.classList.add(meta?.kind === 'html' ? 'agu-web-mention' : 'agu-doc-mention');
      if (meta?.name) {
        a.setAttribute('title', `点击查看 ${meta.name}`);
      }
      return;
    }
    if (/^file:\/\//i.test(href)) {
      let decoded = href;
      try {
        decoded = decodeURIComponent(href);
      } catch {
        // keep original href if malformed percent-encoding
      }
      a.setAttribute('href', '#');
      a.setAttribute('data-file-path', decoded);
      a.classList.add(linkClassForPath(decoded));
      a.setAttribute('title', `点击查看 ${a.textContent?.trim() || decoded}`);
      return;
    }
    if (!href) {
      const text = (a.textContent || '').trim();
      if (isLikelyFilePath(text)) {
        a.setAttribute('href', '#');
        a.setAttribute('data-file-path', text);
        a.classList.add(linkClassForPath(text));
        a.setAttribute('title', `点击查看 ${text}`);
      }
      return;
    }
    if (
      href.startsWith('/p/') ||
      href.startsWith('/w/') ||
      href.startsWith('/b/') ||
      href.startsWith('/g/') ||
      href.startsWith('/api/artifacts/')
    ) {
      a.classList.add('agu-web-mention');
      a.setAttribute('title', '点击在工作台打开网页预览');
      return;
    }
    if (/^https?:\/\//i.test(href) && !a.classList.contains('agu-thread-mention')) {
      a.classList.add('agu-web-mention');
      return;
    }
    if (
      !href.startsWith('#') &&
      !href.startsWith('mailto:') &&
      !href.startsWith('agu-thread://') &&
      isLikelyFilePath(href)
    ) {
      a.classList.add(linkClassForPath(href));
      a.setAttribute('title', `点击查看 ${a.textContent?.trim() || href}`);
    }
  });

  if (!enableFiles) {
    return tpl.innerHTML;
  }

  // 1. Mark inline <code> containing a file path (including Chinese/space filenames like `方案一 蚁巢纪元.md`)
  tpl.content.querySelectorAll('code').forEach((code) => {
    if (code.closest('pre') || code.closest('a')) return;
    const text = (code.textContent || '').trim();
    if (isLikelyFilePath(text)) {
      code.classList.add('agu-file-code');
      code.setAttribute('data-file-path', text);
      code.setAttribute('title', `点击查看 ${text}`);
    }
  });

  // 2. Wrap <strong>/<b> whose entire text is a filename (e.g. **方案一 蚁巢纪元.md**)
  tpl.content.querySelectorAll('strong, b').forEach((el) => {
    if (el.closest('a, pre, code') || el.querySelector('a, code')) return;
    const text = (el.textContent || '').trim();
    if (isLikelyFilePath(text)) {
      const a = document.createElement('a');
      a.className = linkClassForPath(text);
      a.setAttribute('href', '#');
      a.setAttribute('data-file-path', text);
      a.setAttribute('title', `点击查看 ${text}`);
      a.textContent = text;
      el.textContent = '';
      el.appendChild(a);
    }
  });

  // 3. Walk plain text nodes outside <a>, <pre>, <code> and linkify single-token file paths
  const walker = document.createTreeWalker(tpl.content, NodeFilter.SHOW_TEXT);
  const textNodes: Text[] = [];
  while (walker.nextNode()) {
    textNodes.push(walker.currentNode as Text);
  }
  for (const node of textNodes) {
    const parent = node.parentElement;
    if (!parent || parent.closest('a, pre, code')) continue;
    const text = node.nodeValue || '';
    PLAIN_FILE_RE.lastIndex = 0;
    if (!PLAIN_FILE_RE.test(text)) continue;
    PLAIN_FILE_RE.lastIndex = 0;
    const frag = document.createDocumentFragment();
    let last = 0;
    let m: RegExpExecArray | null;
    while ((m = PLAIN_FILE_RE.exec(text)) !== null) {
      if (m.index > last) {
        frag.appendChild(document.createTextNode(text.slice(last, m.index)));
      }
      const a = document.createElement('a');
      a.className = linkClassForPath(m[1]);
      a.setAttribute('href', '#');
      a.setAttribute('data-file-path', m[1]);
      a.setAttribute('title', `点击查看 ${m[1]}`);
      a.textContent = m[1];
      frag.appendChild(a);
      last = m.index + m[1].length;
    }
    if (last < text.length) {
      frag.appendChild(document.createTextNode(text.slice(last)));
    }
    node.parentNode?.replaceChild(frag, node);
  }

  // 4. Wrap tables in a horizontally scrollable rounded card so wide Markdown tables stay crisp
  tpl.content.querySelectorAll('table').forEach((table) => {
    if (table.parentElement?.classList.contains('agu-table-wrap')) return;
    const wrap = document.createElement('div');
    wrap.className = 'agu-table-wrap';
    table.parentNode?.insertBefore(wrap, table);
    wrap.appendChild(table);
  });

  // 5. Enhance fenced code blocks with a subtle language bar and one-click Copy button
  tpl.content.querySelectorAll('pre').forEach((pre) => {
    if (pre.parentElement?.classList.contains('agu-code-block')) return;
    const codeEl = pre.querySelector('code');
    const langMatch = codeEl?.className.match(/language-([a-zA-Z0-9_+#.-]+)/i);
    const lang = langMatch ? langMatch[1].toLowerCase() : '';
    const box = document.createElement('div');
    box.className = 'agu-code-block';

    const bar = document.createElement('div');
    bar.className = 'agu-code-bar';

    const label = document.createElement('span');
    label.className = 'agu-code-lang';
    label.textContent = lang || 'code';

    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'agu-code-copy';
    btn.setAttribute('data-copy-code', '1');
    btn.textContent = '复制';

    bar.appendChild(label);
    bar.appendChild(btn);

    pre.parentNode?.insertBefore(box, pre);
    box.appendChild(bar);
    box.appendChild(pre);
  });

  return tpl.innerHTML;
}

export function Markdown({
  content,
  className = '',
  live,
  projectId,
  threadId,
  basePath,
  threads,
  artifacts,
  onOpenFile,
  onOpenImage,
  onOpenUrl,
  onOpenThread,
  onOpenArtifactById,
}: MarkdownProps) {
  const html = useMemo(() => {
    let src = content || '';
    const threadTokenMap: MarkdownThreadRef[] = [];
    const artifactTokenMap: MarkdownArtifactRef[] = [];
    const artifactById = new Map<string, MarkdownArtifactRef>();
    for (const a of artifacts || []) {
      artifactById.set(a.id, a);
    }

    // 1. Auto-linkify explicit published artifact names in plain prose (longest-first, skip inside markdown link targets/labels).
    if (artifacts && artifacts.length > 0 && onOpenArtifactById) {
      const sortedArts = artifacts
        .filter((a) => a.name && a.name.length >= 4)
        .sort((a, b) => b.name.length - a.name.length)
        .slice(0, 24);
      for (const a of sortedArts) {
        if (!src.includes(a.name)) continue;
        // Skip replacing if already written as an explicit markdown link `[...](agu-artifact://...)` for this name
        const placeholder = `AGUARTTOKEN${artifactTokenMap.length}END`;
        const re = new RegExp(`(?<![\\[/\\\\(])${escapeRegExp(a.name)}(?!\\]\\(|\\))`, 'g');
        const next = src.replace(re, placeholder);
        if (next !== src) {
          src = next;
          artifactTokenMap.push(a);
        }
      }
    }

    // 2. Auto-linkify known session titles inside coordinator prose (skipping fenced code blocks, inline code, and URLs).
    if (threads && threads.length > 0 && onOpenThread) {
      const sorted = threads
        .filter((t) => t.title && t.title.length >= 2)
        .sort((a, b) => b.title.length - a.title.length)
        .slice(0, 32);
      const replaceOutsideCodeAndUrls = (text: string, needle: string, replacement: string): string => {
        const rx = new RegExp(escapeRegExp(needle), 'g');
        // Split out fenced code blocks, inline code spans, and http(s) URLs so they are never corrupted.
        const segs = text.split(/(```[\s\S]*?```|`[^`\n]+`|https?:\/\/[^\s)>"']+)/g);
        return segs
          .map((seg, i) => (i % 2 === 1 ? seg : seg.replace(rx, replacement)))
          .join('');
      };
      for (const t of sorted) {
        if (!src.includes(t.title)) continue;
        const placeholder = `AGUTHTOKEN${threadTokenMap.length}END`;
        const next = replaceOutsideCodeAndUrls(src, t.title, placeholder);
        if (next !== src) {
          src = next;
          threadTokenMap.push(t);
        }
      }
    }

    let raw = marked.parse(src, { async: false }) as string;

    artifactTokenMap.forEach((a, idx) => {
      const placeholder = `AGUARTTOKEN${idx}END`;
      const cls = a.kind === 'html' ? 'agu-web-mention' : 'agu-doc-mention';
      raw = raw
        .split(placeholder)
        .join(
          `<a class="${cls}" href="agu-artifact://${a.id}" data-artifact-id="${a.id}" title="点击查看 ${escapeHTML(a.name)}">${escapeHTML(a.name)}</a>`,
        );
    });

    threadTokenMap.forEach((t, idx) => {
      const placeholder = `AGUTHTOKEN${idx}END`;
      const safeTitle = escapeHTML(t.title);
      let icClass = 'done';
      let icGlyph = '✓';
      if (t.status === 'running' || t.status === 'queued') {
        icClass = 'run';
        icGlyph = '•';
      } else if (
        t.status === 'waiting_decision' ||
        t.status === 'waiting_permission'
      ) {
        icClass = 'wait';
        icGlyph = '!';
      } else if (t.status === 'failed' || t.status === 'blocked') {
        icClass = 'err';
        icGlyph = '!';
      }
      raw = raw
        .split(placeholder)
        .join(
          `<a class="agu-thread-mention" href="agu-thread://${t.id}" data-thread-id="${t.id}"><span class="agu-tm-ic ${icClass}">${icGlyph}</span><span>${safeTitle}</span></a>`,
        );
    });

    const sanitized = DOMPurify.sanitize(raw, {
      USE_PROFILES: { html: true },
      ALLOW_DATA_ATTR: false,
      ALLOWED_URI_REGEXP:
        /^(?:(?:https?|mailto|file|agu-thread|agu-artifact):|[a-z]:[\\/]|[^a-z]|[a-z+.\-]+(?:[^a-z+.\-:]|$))/i,
      ADD_ATTR: ['target', 'rel', 'data-thread-id', 'data-artifact-id', 'data-file-path'],
    });
    return linkifyHTML(sanitized, Boolean(onOpenFile), artifactById, projectId, threadId, basePath);
  }, [content, projectId, threadId, basePath, threads, artifacts, onOpenThread, onOpenFile, onOpenArtifactById]);

  const handleClick = (e: React.MouseEvent<HTMLDivElement>) => {
    const target = e.target as HTMLElement | null;
    if (!target) return;

    // -1. Code block copy button
    const copyBtn = target.closest('[data-copy-code]') as HTMLButtonElement | null;
    if (copyBtn) {
      e.preventDefault();
      e.stopPropagation();
      const codeEl = copyBtn.closest('.agu-code-block')?.querySelector('pre code, pre');
      const codeText = codeEl?.textContent || '';
      const markCopied = () => {
        copyBtn.textContent = '已复制';
        copyBtn.setAttribute('data-copied', '1');
        window.setTimeout(() => {
          copyBtn.textContent = '复制';
          copyBtn.removeAttribute('data-copied');
        }, 1500);
      };
      if (navigator.clipboard && window.isSecureContext) {
        void navigator.clipboard.writeText(codeText).then(markCopied).catch(() => {});
      } else {
        try {
          const ta = document.createElement('textarea');
          ta.value = codeText;
          ta.style.position = 'fixed';
          ta.style.opacity = '0';
          document.body.appendChild(ta);
          ta.select();
          document.execCommand('copy');
          document.body.removeChild(ta);
          markCopied();
        } catch {
          // ignore
        }
      }
      return;
    }

    // 0. Inline Markdown images -> open in floating Image Lightbox (full-res original) without closing underlying doc
    if (target.tagName === 'IMG') {
      const img = target as HTMLImageElement;
      const rawSrc = (img.getAttribute('data-full-src') || img.getAttribute('src') || img.currentSrc || '').trim();
      const isSafeImgUrl = /^https?:\/\//i.test(rawSrc) || (rawSrc.startsWith('/') && !rawSrc.startsWith('//'));
      if (rawSrc && isSafeImgUrl) {
        e.preventDefault();
        const orig = img.getAttribute('data-orig-src') || '';
        const name =
          img.getAttribute('alt')?.trim() ||
          orig.split(/[/\\]/).pop() ||
          rawSrc.split('/').pop()?.split('?')[0] ||
          '图片预览';
        if (onOpenImage) {
          let openSrc = rawSrc;
          if (/^\/api\/projects\/[^/]+\/file\/raw(?:\?|$)/i.test(openSrc)) {
            openSrc += (openSrc.includes('?') ? '&' : '?') + `_ts=${Date.now()}`;
          }
          onOpenImage(openSrc, name);
        } else if (orig && onOpenFile) {
          onOpenFile(orig);
        }
        return;
      }
    }

    const SAFE_ID_RE = /^[a-zA-Z0-9_-]+$/;

    // 1. Artifact mention (`agu-artifact://...` or `data-artifact-id`)
    const artEl = target.closest('[data-artifact-id]');
    if (artEl && onOpenArtifactById) {
      const aid = (artEl.getAttribute('data-artifact-id') || '').trim();
      if (aid && SAFE_ID_RE.test(aid)) {
        e.preventDefault();
        onOpenArtifactById(aid);
        return;
      }
    }

    // 2. Explicit data-file-path (from linkified text, bold filename, or inline <code>)
    const fileEl = target.closest('[data-file-path]');
    if (fileEl && onOpenFile) {
      const fp = (fileEl.getAttribute('data-file-path') || '').trim();
      if (fp) {
        e.preventDefault();
        onOpenFile(fp);
        return;
      }
    }

    // 3. Anchors (artifact links, thread links, web URLs, preview paths, relative file links)
    const anchor = target.closest('a');
    if (anchor) {
      const href = (anchor.getAttribute('href') || '').trim();
      const label = (anchor.textContent || '').trim();
      if (href.startsWith('agu-artifact://') && onOpenArtifactById) {
        e.preventDefault();
        const aid = href.slice('agu-artifact://'.length).trim();
        if (SAFE_ID_RE.test(aid)) onOpenArtifactById(aid);
        return;
      }
      const tid = (anchor.getAttribute('data-thread-id') || '').trim();
      if (tid && SAFE_ID_RE.test(tid) && onOpenThread) {
        e.preventDefault();
        onOpenThread(tid);
        return;
      }
      if (href.startsWith('agu-thread://') && onOpenThread) {
        e.preventDefault();
        const rawTid = href.slice('agu-thread://'.length).trim();
        if (SAFE_ID_RE.test(rawTid)) onOpenThread(rawTid);
        return;
      }
      if (href.startsWith('/api/artifacts/')) {
        e.preventDefault();
        if (href.includes('download=1')) {
          const dl = document.createElement('a');
          dl.href = withToken(href);
          dl.download = label || '';
          document.body.appendChild(dl);
          dl.click();
          dl.remove();
          return;
        }
        const m = /^\/api\/artifacts\/([^/?#]+)\/raw(?:\?|$)/i.exec(href);
        if (m && onOpenArtifactById) {
          onOpenArtifactById(m[1]);
          return;
        }
        if (onOpenUrl) {
          onOpenUrl(href, label || href);
          return;
        }
        window.open(withToken(href), '_blank', 'noopener,noreferrer');
        return;
      }
      // Web URLs & server preview paths open right inside the in-app Split Viewer
      if (
        /^https?:\/\//i.test(href) ||
        href.startsWith('/p/') ||
        href.startsWith('/w/') ||
        href.startsWith('/b/') ||
        href.startsWith('/g/')
      ) {
        if (onOpenUrl) {
          e.preventDefault();
          onOpenUrl(href, label || href);
          return;
        }
        anchor.setAttribute('target', '_blank');
        anchor.setAttribute('rel', 'noopener noreferrer');
        return;
      }
      if (href && !href.startsWith('#') && !href.startsWith('mailto:') && onOpenFile) {
        e.preventDefault();
        try {
          onOpenFile(decodeURIComponent(href));
        } catch {
          onOpenFile(href);
        }
        return;
      }
      return;
    }

    // 4. Fallback for inline <code> file paths
    const code = target.closest('code');
    if (code && !code.closest('pre') && onOpenFile) {
      const text = (code.textContent || '').trim();
      if (isLikelyFilePath(text)) {
        e.preventDefault();
        onOpenFile(text);
      }
    }
  };

  return (
    <div
      className={`agu-prose ${live ? 'live' : ''} ${className}`}
      onClick={handleClick}
      dangerouslySetInnerHTML={{ __html: html }}
    />
  );
}
