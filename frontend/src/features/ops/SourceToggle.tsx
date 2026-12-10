import { usePatchSource } from "../../api/queries";
import type { SourceConfigDTO } from "../../api/types";
import { useToast } from "../../components/ui/Toast";

interface SourceToggleProps {
  source: SourceConfigDTO;
}

export function SourceToggle({ source }: SourceToggleProps) {
  const patchSource = usePatchSource();
  const { toast } = useToast();

  const handleToggle = async () => {
    if (patchSource.isPending) return;
    const nextEnabled = !source.enabled;
    try {
      await patchSource.mutateAsync({
        source: source.source,
        enabled: nextEnabled,
      });
      toast({
        type: "success",
        title: `Đã ${nextEnabled ? "bật" : "tắt"} nguồn ${source.source}`,
      });
    } catch (err) {
      toast({
        type: "error",
        title: `Không thể cập nhật nguồn ${source.source}`,
        message: err instanceof Error ? err.message : "Đã xảy ra lỗi không xác định.",
      });
    }
  };

  return (
    <div className="source-toggle">
      <span className="source-toggle__name">{source.source}</span>
      <button
        type="button"
        role="switch"
        aria-checked={source.enabled}
        aria-label={`${source.enabled ? "Tắt" : "Bật"} nguồn ${source.source}`}
        className={`toggle-button ${source.enabled ? "toggle-button--on" : ""}`}
        disabled={patchSource.isPending}
        onClick={() => void handleToggle()}
      >
        <span className="toggle-button__thumb" />
        <span className="toggle-button__text">
          {source.enabled ? "Bật" : "Tắt"}
        </span>
      </button>
      <span className="source-toggle__updated">
        {new Date(source.updated_at).toLocaleString("vi-VN")}
      </span>
    </div>
  );
}
