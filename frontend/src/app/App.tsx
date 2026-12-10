import { ErrorBoundary } from "../components/ui/ErrorBoundary";
import { ToastProvider } from "../components/ui/Toast";
import { Router } from "./router";

export function App() {
  return (
    <ToastProvider>
      <ErrorBoundary
        fallback={
          <div className="error-banner" role="alert">
            Đã xảy ra lỗi ứng dụng. Vui lòng tải lại trang.
          </div>
        }
      >
        <Router />
      </ErrorBoundary>
    </ToastProvider>
  );
}
