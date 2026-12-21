import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentProps,
  type CSSProperties,
  type Ref,
} from "react";
import type { ExtraProps } from "streamdown";
import { useTranslation } from "react-i18next";
import { Maximize2 } from "lucide-react";
import { cn } from "cn";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogTitle,
} from "@/components/ui/dialog";
import { analyzeHastTable, type HastLikeNode } from "./table-layout";

// Keep Streamdown's cell rendering; mount the expand dialog on demand so
// scrolling through messages with tables never pays Radix Dialog or re-render
// costs for closed tables.
export function ResponseTable({
  children,
  className,
  node,
  style,
  ...props
}: ComponentProps<"table"> & ExtraProps) {
  const { t } = useTranslation();
  const frameRef = useRef<HTMLDivElement>(null);
  const scrollRef = useRef<HTMLDivElement>(null);
  const inlineTableRef = useRef<HTMLTableElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const widthsRef = useRef({ scroller: 0, table: 0 });
  const scrollLeftRef = useRef(0);
  const [open, setOpen] = useState(false);

  const layout = useMemo(
    () => analyzeHastTable(node as HastLikeNode | undefined),
    [node],
  );

  const applyScrollEdges = useCallback((scrollLeft: number) => {
    const frame = frameRef.current;
    if (!frame) return;
    const { scroller, table } = widthsRef.current;
    const left = scrollLeft > 1;
    const right = table > 0 && scroller > 0 && scrollLeft + scroller < table - 1;
    frame.toggleAttribute("data-scroll-left", left);
    frame.toggleAttribute("data-scroll-right", right);
  }, []);

  const handleScroll = useCallback(() => {
    const scroller = scrollRef.current;
    if (!scroller) return;
    if (widthsRef.current.scroller === 0 || widthsRef.current.table === 0) {
      widthsRef.current.scroller = scroller.clientWidth;
      widthsRef.current.table = scroller.scrollWidth;
    }
    const left = scroller.scrollLeft;
    scrollLeftRef.current = left;
    applyScrollEdges(left);
  }, [applyScrollEdges]);

  useEffect(() => {
    const scroller = scrollRef.current;
    const table = inlineTableRef.current;
    if (!scroller) return;
    if (typeof ResizeObserver === "undefined") {
      widthsRef.current = {
        scroller: scroller.clientWidth,
        table: scroller.scrollWidth,
      };
      scrollLeftRef.current = scroller.scrollLeft;
      applyScrollEdges(scrollLeftRef.current);
      return;
    }
    const observer = new ResizeObserver((entries) => {
      for (const entry of entries) {
        const width =
          entry.borderBoxSize?.[0]?.inlineSize ?? entry.contentRect.width;
        if (entry.target === scroller) {
          widthsRef.current.scroller = width;
        } else if (entry.target === table) {
          widthsRef.current.table = width;
        }
      }
      // Use the tracked horizontal offset instead of reading `scroller.scrollLeft`
      // inside ResizeObserver (which forces a second layout pass during scroll).
      applyScrollEdges(scrollLeftRef.current);
    });
    observer.observe(scroller);
    if (table) observer.observe(table);
    return () => observer.disconnect();
  }, [applyScrollEdges, layout]);

  const blockStyle = useMemo<CSSProperties | undefined>(
    () =>
      layout
        ? ({
            "--table-min-width": `${layout.minWidthEm}em`,
            "--table-pref-width": `${layout.prefWidthEm}em`,
          } as CSSProperties)
        : undefined,
    [layout],
  );

  const tableStyle = useMemo<CSSProperties | undefined>(
    () =>
      layout
        ? ({
            ...style,
            "--table-min-width": `${layout.minWidthEm}em`,
          } as CSSProperties)
        : style,
    [layout, style],
  );

  const colgroup = layout ? (
    <colgroup>
      {layout.columns.map((column, index) => (
        <col key={index} style={{ width: `${column.weight}%` }} />
      ))}
    </colgroup>
  ) : null;

  const renderTable = (ref?: Ref<HTMLTableElement>) => (
    <table
      {...props}
      ref={ref}
      style={tableStyle}
      data-streamdown="table"
      data-sized={layout ? "" : undefined}
      className={cn("response-table", className)}
    >
      {colgroup}
      {children}
    </table>
  );

  return (
    <>
      <div
        className="response-table-block group/response-table relative flex min-w-0 flex-col"
        style={blockStyle}
      >
        <div className="response-table-actions">
          <Button
            ref={triggerRef}
            variant="outline"
            size="icon-xs"
            aria-label={t("chat.expandTable")}
            title={t("chat.expandTable")}
            aria-haspopup="dialog"
            aria-expanded={open}
            className="bg-background text-muted-foreground hover:text-foreground focus-visible:text-foreground"
            onClick={() => setOpen(true)}
          >
            <Maximize2 />
          </Button>
        </div>
        <div
          ref={frameRef}
          className="response-table-frame relative min-w-0 overflow-hidden rounded-md border border-border"
        >
          <div
            ref={scrollRef}
            className="response-table-scroll overflow-x-auto outline-none"
            role="region"
            aria-label={t("chat.tableContent")}
            tabIndex={0}
            onScroll={handleScroll}
          >
            {renderTable(inlineTableRef)}
          </div>
        </div>
      </div>
      {open && (
        <Dialog open onOpenChange={setOpen}>
          <DialogContent
            className="flex h-[calc(100dvh-2rem)] flex-col pt-12 sm:max-w-[calc(100%-2rem)]"
            aria-describedby={undefined}
            onCloseAutoFocus={(event) => {
              event.preventDefault();
              triggerRef.current?.focus();
            }}
          >
            <DialogTitle className="sr-only">{t("chat.expandTable")}</DialogTitle>
            <div
              className="response-table-preview min-h-0 flex-1 overflow-auto rounded-md border border-border outline-none focus-visible:border-foreground/30"
              role="region"
              aria-label={t("chat.tableContent")}
              tabIndex={0}
            >
              {renderTable()}
            </div>
          </DialogContent>
        </Dialog>
      )}
    </>
  );
}
