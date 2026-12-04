import { usePatchSource } from "../api/queries";
import type { SourceConfigDTO } from "../api/types";

interface SourceToggleProps {
  source: SourceConfigDTO;
}

export function SourceToggle({ source }: SourceToggleProps) {
  const patchSource = usePatchSource();

  const handleToggle = () => {
    void patchSource.mutate({ source: source.source, enabled: !source.enabled });
  };

  return (
    <label className="source-toggle" aria-checked={source.enabled} role="switch">
      <span className="source-toggle__name">{source.source}</span>
      <button
        type="button"
        className={`toggle-button ${source.enabled ? "toggle-button--on" : ""}`}
        onClick={handleToggle}
        aria-pressed={source.enabled}
      >
        <span className="toggle-button__thumb" />
        <span className="toggle-button__text">{source.enabled ? "Bật" : "Tắt"}</span>
      </button>
      <span className="source-toggle__updated">
        {new Date(source.updated_at).toLocaleString("vi-VN")}
      </span>
    </label>
  );
}
