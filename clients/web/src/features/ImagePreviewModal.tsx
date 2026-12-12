import { Download, ExternalLink, RotateCcw, RotateCw, ShieldCheck, X, ZoomIn, ZoomOut } from 'lucide-react';
import { useEffect, useState } from 'react';
import { apiFetchBlob, apiFetchText, resolveAssetUrl } from '../core/protocol';
import { useNexStore } from '../core/store';
import { formatMsg } from '../i18n/messages';

const MIN_ZOOM = 0.5;
const MAX_ZOOM = 3;
const ZOOM_STEP = 0.25;

/**
 * Translucent fullscreen media lightbox for images, PDFs, and sandboxed HTML artifacts.
 * - Images: zoom / rotate / reset actions at the bottom center.
 * - PDFs: embedded iframe (using blob URL when fetched with Bearer auth if needed).
 * - HTML: fetched and rendered in a sandboxed iframe (`srcDoc` + `sandbox="allow-scripts allow-forms"`)
 *   so interactive HTML reports/mockups work safely inside the page without accessing same-origin APIs.
 */
export function ImagePreviewModal() {
  const previewImage = useNexStore((s) => s.previewImage);
  const closeImagePreview = useNexStore((s) => s.closeImagePreview);
  const locale = useNexStore((s) => s.locale);
  const [zoom, setZoom] = useState(1);
  const [rotation, setRotation] = useState(0);
  const [htmlContent, setHtmlContent] = useState<string | null>(null);
  const [blobUrl, setBlobUrl] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);

  const isHtml = previewImage?.kind === 'html';
  const isPdf = Boolean(
    previewImage && (previewImage.kind === 'pdf' || previewImage.src.startsWith('data:application/pdf')),
  );

  useEffect(() => {
    setZoom(1);
    setRotation(0);
    setHtmlContent(null);
    setLoadError(null);
  }, [previewImage]);

  useEffect(() => {
    if (!previewImage) return;
    if (!isHtml && !isPdf) return;
    // data: or blob: URLs can be used directly without fetching
    if (previewImage.src.startsWith('data:') || previewImage.src.startsWith('blob:')) {
      setLoading(false);
      return;
    }

    let cancelled = false;
    let createdBlobUrl: string | null = null;
    setLoading(true);
    setLoadError(null);
    setHtmlContent(null);
    setBlobUrl(null);

    const loadPreview = async () => {
      try {
        if (isHtml) {
          const text = await apiFetchText(previewImage.src);
          if (!cancelled) {
            setHtmlContent(text);
            setLoading(false);
          }
        } else {
          const { blob } = await apiFetchBlob(previewImage.src);
          const pdfBlob = blob.type === 'application/pdf' ? blob : new Blob([blob], { type: 'application/pdf' });
          createdBlobUrl = URL.createObjectURL(pdfBlob);
          if (!cancelled) {
            setBlobUrl(createdBlobUrl);
            setLoading(false);
          }
        }
      } catch (err) {
        if (!cancelled) {
          setLoadError(err instanceof Error ? err.message : String(err));
          setLoading(false);
        }
      }
    };
    void loadPreview();

    return () => {
      cancelled = true;
      if (createdBlobUrl) URL.revokeObjectURL(createdBlobUrl);
    };
  }, [previewImage, isHtml, isPdf]);

  useEffect(() => {
    if (!previewImage) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        closeImagePreview();
      } else if (!isPdf && !isHtml) {
        if (e.key === '+' || e.key === '=') {
          e.preventDefault();
          setZoom((z) => Math.min(MAX_ZOOM, Number((z + ZOOM_STEP).toFixed(2))));
        } else if (e.key === '-') {
          e.preventDefault();
          setZoom((z) => Math.max(MIN_ZOOM, Number((z - ZOOM_STEP).toFixed(2))));
        } else if (e.key === '0') {
          e.preventDefault();
          setZoom(1);
          setRotation(0);
        } else if (e.key === 'r' || e.key === 'R') {
          e.preventDefault();
          setRotation((deg) => (deg + 90) % 360);
        }
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [previewImage, closeImagePreview, isPdf, isHtml]);

  if (!previewImage) return null;

  const downloadHref = previewImage.downloadUrl
    ? resolveAssetUrl(previewImage.downloadUrl)
    : !previewImage.src.startsWith('data:') && !previewImage.src.startsWith('blob:')
      ? resolveAssetUrl(
          previewImage.src.includes('?') ? `${previewImage.src}&download=1` : `${previewImage.src}?download=1`,
        )
      : undefined;

  const effectivePdfSrc =
    previewImage.src.startsWith('data:') || previewImage.src.startsWith('blob:')
      ? previewImage.src
      : blobUrl || resolveAssetUrl(previewImage.src);

  return (
    <div
      data-testid="image-preview-modal"
      role="dialog"
      aria-modal="true"
      aria-label={previewImage.alt || (isHtml ? 'HTML preview' : isPdf ? 'PDF preview' : 'Image preview')}
      onClick={closeImagePreview}
      className="nex-dialog-overlay fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4 sm:p-6 backdrop-blur-sm"
    >
      {/* Top-right close button (for image lightbox mode) */}
      {!isPdf && !isHtml ? (
        <button
          type="button"
          data-testid="image-preview-close"
          onClick={(e) => {
            e.stopPropagation();
            closeImagePreview();
          }}
          title={formatMsg(locale, 'common.close')}
          aria-label={formatMsg(locale, 'common.close')}
          className="fixed right-5 top-5 z-10 flex size-10 items-center justify-center rounded-full border border-white/15 bg-black/60 text-white shadow-lg backdrop-blur-md transition-colors hover:bg-white/20"
        >
          <X className="size-5" />
        </button>
      ) : null}

      {/* Main media content */}
      {isHtml || isPdf ? (
        <div
          data-testid={isHtml ? 'html-preview-container' : 'pdf-preview-container'}
          onClick={(e) => e.stopPropagation()}
          className="nex-dialog-content flex h-[88vh] w-[92vw] max-w-6xl flex-col overflow-hidden rounded-2xl border border-border bg-surface shadow-2xl"
        >
          <div className="flex shrink-0 items-center justify-between gap-3 border-b border-border bg-card px-4 py-2.5">
            <div className="flex min-w-0 items-center gap-2">
              <span className="truncate text-ui-sm font-medium text-foreground">
                {previewImage.alt || (isHtml ? 'HTML' : 'PDF')}
              </span>
              {isHtml ? (
                <span className="inline-flex shrink-0 items-center gap-1 rounded-full border border-border bg-surface px-2 py-0.5 text-[11px] text-foreground-subtle">
                  <ShieldCheck className="size-3 text-success" />
                  {formatMsg(locale, 'artifact.sandboxHint')}
                </span>
              ) : null}
            </div>
            <div className="flex shrink-0 items-center gap-1.5">
              {downloadHref ? (
                <a
                  href={downloadHref}
                  download={previewImage.alt || undefined}
                  className="inline-flex h-7 items-center gap-1 rounded-md border border-border bg-surface px-2.5 text-ui-xs font-medium text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
                >
                  <Download className="size-3.5" />
                  <span>{formatMsg(locale, 'artifact.download')}</span>
                </a>
              ) : null}
              {!isHtml && !previewImage.src.startsWith('data:') ? (
                <a
                  href={resolveAssetUrl(previewImage.src)}
                  target="_blank"
                  rel="noreferrer"
                  title={formatMsg(locale, 'artifact.openInNewTab')}
                  className="inline-flex size-7 items-center justify-center rounded-md border border-border bg-surface text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
                >
                  <ExternalLink className="size-3.5" />
                </a>
              ) : null}
              <button
                type="button"
                data-testid="image-preview-close"
                onClick={closeImagePreview}
                title={formatMsg(locale, 'common.close')}
                aria-label={formatMsg(locale, 'common.close')}
                className="inline-flex size-7 items-center justify-center rounded-md text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
              >
                <X className="size-4" />
              </button>
            </div>
          </div>

          <div className="relative flex min-h-0 flex-1 bg-white">
            {loading ? (
              <div className="flex flex-1 items-center justify-center bg-surface text-ui-sm text-foreground-subtle">
                {formatMsg(locale, 'artifact.loadingPreview')}
              </div>
            ) : loadError ? (
              <div className="flex flex-1 flex-col items-center justify-center gap-2 bg-surface px-6 text-center text-ui-sm text-destructive">
                <div>{formatMsg(locale, 'artifact.previewFailed')}</div>
                <div className="font-mono text-ui-xs text-foreground-subtlest">{loadError}</div>
              </div>
            ) : isHtml ? (
              <iframe
                data-testid="html-preview-iframe"
                sandbox="allow-scripts allow-forms allow-downloads allow-popups"
                srcDoc={htmlContent ?? ''}
                title={previewImage.alt || 'HTML preview'}
                className="h-full w-full flex-1 border-0 bg-white"
              />
            ) : (
              <iframe
                data-testid="pdf-preview-iframe"
                src={effectivePdfSrc}
                title={previewImage.alt || 'PDF preview'}
                className="h-full w-full flex-1 border-0 bg-white"
              />
            )}
          </div>
        </div>
      ) : (
        <div
          onClick={(e) => e.stopPropagation()}
          className="nex-dialog-content flex items-center justify-center"
        >
          <img
            data-testid="image-preview-img"
            src={previewImage.src}
            alt={previewImage.alt || 'preview'}
            style={{ transform: `scale(${zoom}) rotate(${rotation}deg)` }}
            className="max-h-[82vh] max-w-[90vw] select-none rounded-xl object-contain shadow-2xl transition-transform duration-150"
          />
        </div>
      )}

      {/* Bottom floating action bar (for images) */}
      {!isPdf && !isHtml ? (
        <div
          onClick={(e) => e.stopPropagation()}
          className="fixed bottom-6 left-1/2 z-10 flex -translate-x-1/2 items-center gap-1 rounded-full border border-white/15 bg-black/65 px-2.5 py-1.5 text-white shadow-xl backdrop-blur-md"
        >
          <button
            type="button"
            onClick={() => setZoom((z) => Math.max(MIN_ZOOM, Number((z - ZOOM_STEP).toFixed(2))))}
            title={formatMsg(locale, 'chat.imagePreview.zoomOut')}
            aria-label={formatMsg(locale, 'chat.imagePreview.zoomOut')}
            className="flex size-8 items-center justify-center rounded-full transition-colors hover:bg-white/15"
          >
            <ZoomOut className="size-4" />
          </button>
          <button
            type="button"
            onClick={() => {
              setZoom(1);
              setRotation(0);
            }}
            title={formatMsg(locale, 'chat.imagePreview.reset')}
            className="min-w-12 rounded-full px-2 py-0.5 text-center font-mono text-ui-xs tabular-nums transition-colors hover:bg-white/15"
          >
            {Math.round(zoom * 100)}%
          </button>
          <button
            type="button"
            onClick={() => setZoom((z) => Math.min(MAX_ZOOM, Number((z + ZOOM_STEP).toFixed(2))))}
            title={formatMsg(locale, 'chat.imagePreview.zoomIn')}
            aria-label={formatMsg(locale, 'chat.imagePreview.zoomIn')}
            className="flex size-8 items-center justify-center rounded-full transition-colors hover:bg-white/15"
          >
            <ZoomIn className="size-4" />
          </button>
          <div className="mx-1 h-4 w-px bg-white/15" />
          <button
            type="button"
            onClick={() => setRotation((deg) => (deg - 90 + 360) % 360)}
            title={formatMsg(locale, 'chat.imagePreview.rotateLeft')}
            aria-label={formatMsg(locale, 'chat.imagePreview.rotateLeft')}
            className="flex size-8 items-center justify-center rounded-full transition-colors hover:bg-white/15"
          >
            <RotateCcw className="size-4" />
          </button>
          <button
            type="button"
            onClick={() => setRotation((deg) => (deg + 90) % 360)}
            title={formatMsg(locale, 'chat.imagePreview.rotateRight')}
            aria-label={formatMsg(locale, 'chat.imagePreview.rotateRight')}
            className="flex size-8 items-center justify-center rounded-full transition-colors hover:bg-white/15"
          >
            <RotateCw className="size-4" />
          </button>
          {downloadHref ? (
            <>
              <div className="mx-1 h-4 w-px bg-white/15" />
              <a
                href={downloadHref}
                download={previewImage.alt || undefined}
                title={formatMsg(locale, 'artifact.download')}
                aria-label={formatMsg(locale, 'artifact.download')}
                className="flex size-8 items-center justify-center rounded-full transition-colors hover:bg-white/15"
              >
                <Download className="size-4" />
              </a>
            </>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
