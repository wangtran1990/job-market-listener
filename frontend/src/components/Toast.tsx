import {
  createContext,
  useCallback,
  useContext,
  useMemo,
  useState,
  type ReactNode,
} from "react";

export type ToastType = "info" | "success" | "warning" | "error";

interface ToastItem {
  id: string;
  title: string;
  message?: string;
  type: ToastType;
}

interface ToastContextValue {
  toast: (item: Omit<ToastItem, "id">) => string;
  dismiss: (id: string) => void;
  toasts: ToastItem[];
}

const ToastContext = createContext<ToastContextValue | null>(null);

let nextId = 0;

/**
 * Simple toast system. Provides `useToast()` to enqueue toasts and renders
 * them in a fixed container. Toasts auto-dismiss after 5 seconds.
 */
export function ToastProvider({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<ToastItem[]>([]);

  const addToast = useCallback(
    (item: Omit<ToastItem, "id">): string => {
      const id = String(++nextId);
      const toastItem: ToastItem = { ...item, id };
      setToasts((prev) => [...prev, toastItem]);
      setTimeout(() => {
        setToasts((prev) => prev.filter((t) => t.id !== id));
      }, 5000);
      return id;
    },
    [],
  );

  const dismiss = useCallback((id: string): void => {
    setToasts((prev) => prev.filter((t) => t.id !== id));
  }, []);

  const value = useMemo<ToastContextValue>(
    () => ({ toast: addToast, dismiss, toasts }),
    [addToast, dismiss, toasts],
  );

  return (
    <ToastContext.Provider value={value}>
      {children}
      <div
        style={{
          position: "fixed",
          top: "1rem",
          right: "1rem",
          display: "flex",
          flexDirection: "column",
          gap: "0.5rem",
          zIndex: 9999,
          pointerEvents: "none",
        }}
      >
        {toasts.map((t) => (
          <div
            key={t.id}
            style={{
              pointerEvents: "auto",
              padding: "0.75rem 1rem",
              borderRadius: "0.5rem",
              color: "#fff",
              minWidth: 260,
              boxShadow: "0 4px 12px rgba(0,0,0,0.15)",
              ...toastStyle(t.type),
            }}
          >
            <div style={{ fontWeight: 600 }}>{t.title}</div>
            {t.message && <div style={{ fontSize: "0.9rem", opacity: 0.95 }}>{t.message}</div>}
            <button
              onClick={() => dismiss(t.id)}
              style={{
                marginLeft: "0.5rem",
                background: "transparent",
                border: "none",
                color: "#fff",
                opacity: 0.7,
                cursor: "pointer",
              }}
            >
              ×
            </button>
          </div>
        ))}
      </div>
    </ToastContext.Provider>
  );
}

function toastStyle(type: ToastType): Record<string, string> {
  switch (type) {
    case "success":
      return { backgroundColor: "#16a34a" };
    case "warning":
      return { backgroundColor: "#ca8a04" };
    case "error":
      return { backgroundColor: "#dc2626" };
    default:
      return { backgroundColor: "#2563eb" };
  }
}

export function useToast(): ToastContextValue {
  const ctx = useContext(ToastContext);
  if (!ctx) {
    throw new Error("useToast must be used within a ToastProvider");
  }
  return ctx;
}
