import { Check, ChevronDown, Search, X } from "lucide-react";
import { useEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";

export type SearchableSelectOption = {
  value: string;
  label: string;
  keywords?: string;
};

type SearchableSelectProps = {
  id?: string;
  value: string;
  options: SearchableSelectOption[];
  placeholder?: string;
  searchPlaceholder?: string;
  emptyText?: string;
  allowClear?: boolean;
  clearLabel?: string;
  disabled?: boolean;
  style?: CSSProperties;
  onChange: (value: string) => void;
};

export function SearchableSelect({
  id,
  value,
  options,
  placeholder,
  searchPlaceholder,
  emptyText,
  allowClear = false,
  clearLabel,
  disabled = false,
  style,
  onChange,
}: SearchableSelectProps) {
  const { t } = useTranslation();
  const resolvedPlaceholder = placeholder ?? t("请选择");
  const resolvedSearchPlaceholder = searchPlaceholder ?? t("输入关键词搜索...");
  const resolvedEmptyText = emptyText ?? t("无匹配项");
  const resolvedClearLabel = clearLabel || t("清空");
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [menuStyle, setMenuStyle] = useState<CSSProperties>({});
  const triggerRef = useRef<HTMLButtonElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);

  const selectedOption = useMemo(
    () => options.find((opt) => opt.value === value),
    [options, value],
  );

  const filteredOptions = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) {
      return options;
    }
    return options.filter((opt) => {
      if (opt.label.toLowerCase().includes(q)) return true;
      if (opt.value.toLowerCase().includes(q)) return true;
      if (opt.keywords && opt.keywords.toLowerCase().includes(q)) return true;
      return false;
    });
  }, [options, query]);

  useEffect(() => {
    if (!open) {
      setQuery("");
      return;
    }

    const updatePosition = () => {
      const rect = triggerRef.current?.getBoundingClientRect();
      if (!rect) return;
      const spaceBelow = window.innerHeight - rect.bottom;
      const openUp = spaceBelow < 240 && rect.top > spaceBelow;
      setMenuStyle({
        position: "fixed",
        left: rect.left,
        width: rect.width,
        ...(openUp
          ? { bottom: window.innerHeight - rect.top + 6 }
          : { top: rect.bottom + 6 }),
        zIndex: 1200,
      });
    };

    updatePosition();
    const timer = window.setTimeout(() => inputRef.current?.focus(), 0);
    const handlePointerDown = (event: MouseEvent) => {
      const target = event.target as Node;
      if (
        triggerRef.current?.contains(target) ||
        menuRef.current?.contains(target)
      ) {
        return;
      }
      setOpen(false);
    };
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        setOpen(false);
      }
    };
    window.addEventListener("resize", updatePosition);
    window.addEventListener("scroll", updatePosition, true);
    document.addEventListener("mousedown", handlePointerDown);
    document.addEventListener("keydown", handleKeyDown);
    return () => {
      window.clearTimeout(timer);
      window.removeEventListener("resize", updatePosition);
      window.removeEventListener("scroll", updatePosition, true);
      document.removeEventListener("mousedown", handlePointerDown);
      document.removeEventListener("keydown", handleKeyDown);
    };
  }, [open]);

  return (
    <div style={{ position: "relative", width: "100%", ...style }}>
      <button
        ref={triggerRef}
        id={id}
        type="button"
        disabled={disabled}
        className={`input searchable-select-trigger${open ? " is-open" : ""}`}
        onClick={() => setOpen((prev) => !prev)}
      >
        <span className="searchable-select-value">
          {selectedOption ? selectedOption.label : resolvedPlaceholder}
        </span>
        <span className="searchable-select-icons">
          {allowClear && value ? (
            <span
              role="button"
              tabIndex={-1}
              aria-label={resolvedClearLabel}
              className="searchable-select-clear"
              onClick={(e) => {
                e.stopPropagation();
                onChange("");
                setOpen(false);
              }}
            >
              <X size={13} />
            </span>
          ) : null}
          <ChevronDown
            size={14}
            style={{
              transform: open ? "rotate(180deg)" : undefined,
              transition: "transform 0.16s ease",
            }}
          />
        </span>
      </button>

      {open && typeof document !== "undefined"
        ? createPortal(
            <div ref={menuRef} className="searchable-select-menu" style={menuStyle}>
              <div className="searchable-select-search">
                <Search size={14} className="searchable-select-search-icon" />
                <input
                  ref={inputRef}
                  type="text"
                  className="input searchable-select-search-input"
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                  placeholder={resolvedSearchPlaceholder}
                />
              </div>

              <div className="searchable-select-list">
                {allowClear ? (
                  <button
                    type="button"
                    className={`searchable-select-option${value === "" ? " is-selected" : ""}`}
                    onClick={() => {
                      onChange("");
                      setOpen(false);
                    }}
                  >
                    <span className="searchable-select-option-label">{clearLabel || resolvedPlaceholder}</span>
                    {value === "" ? <Check size={14} className="searchable-select-check" /> : null}
                  </button>
                ) : null}

                {filteredOptions.length === 0 ? (
                  <div className="searchable-select-empty">{resolvedEmptyText}</div>
                ) : (
                  filteredOptions.map((opt) => {
                    const isSelected = opt.value === value;
                    return (
                      <button
                        key={opt.value}
                        type="button"
                        className={`searchable-select-option${isSelected ? " is-selected" : ""}`}
                        onClick={() => {
                          onChange(opt.value);
                          setOpen(false);
                        }}
                      >
                        <span className="searchable-select-option-label">{opt.label}</span>
                        {isSelected ? <Check size={14} className="searchable-select-check" /> : null}
                      </button>
                    );
                  })
                )}
              </div>
            </div>,
            document.body,
          )
        : null}
    </div>
  );
}
