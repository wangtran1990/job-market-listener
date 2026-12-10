import { useCallback, useRef, useState } from "react";

const MAX_SIZE_MB = 5;
const MAX_SIZE_BYTES = MAX_SIZE_MB * 1024 * 1024;

interface FileDropzoneProps {
  onFile: (file: File) => void;
  accept?: string;
}

export function FileDropzone({ onFile, accept = ".pdf,.docx" }: FileDropzoneProps) {
  const [drag, setDrag] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const inputRef = useRef<HTMLInputElement>(null);

  const validate = useCallback((file: File): string | null => {
    const sizeOk = file.size <= MAX_SIZE_BYTES;
    const lowerName = file.name.toLowerCase();
    const nameOk = lowerName.endsWith(".pdf") || lowerName.endsWith(".docx");
    if (!sizeOk || !nameOk) {
      return "Tệp phải là PDF hoặc DOCX và không vượt quá 5MB.";
    }
    return null;
  }, []);

  const handleDrop = useCallback(
    (e: React.DragEvent<HTMLDivElement>) => {
      e.preventDefault();
      setDrag(false);
      const file = e.dataTransfer?.files[0];
      if (!file) return;
      const err = validate(file);
      if (err) {
        setError(err);
        return;
      }
      setError(null);
      onFile(file);
    },
    [validate, onFile],
  );

  const handleSelect = useCallback(
    (e: React.ChangeEvent<HTMLInputElement>) => {
      const file = e.target.files?.[0];
      if (!file) return;
      const err = validate(file);
      if (err) {
        setError(err);
        e.target.value = "";
        return;
      }
      setError(null);
      onFile(file);
      e.target.value = "";
    },
    [validate, onFile],
  );

  const browse = useCallback(() => {
    inputRef.current?.click();
  }, []);

  return (
    <div
      className={`file-dropzone ${drag ? "file-dropzone--drag" : ""} ${error ? "file-dropzone--error" : ""}`}
      onDragEnter={(e) => {
        e.preventDefault();
        setDrag(true);
      }}
      onDragOver={(e) => {
        e.preventDefault();
        setDrag(true);
      }}
      onDragLeave={(e) => {
        e.preventDefault();
        setDrag(false);
      }}
      onDrop={handleDrop}
    >
      <input
        ref={inputRef}
        type="file"
        accept={accept}
        className="sr-only"
        onChange={handleSelect}
        aria-label="Chọn tệp CV (PDF/DOCX)"
      />
      <button type="button" className="dropzone__browse" onClick={browse}>
        {drag ? "Thả tệp ở đây" : "Chọn tệp CV"}
      </button>
      <span className="dropzone__hint">
        PDF hoặc DOCX · tối đa {MAX_SIZE_MB}MB
      </span>
      {error && (
        <span className="dropzone__error" role="alert">
          {error}
        </span>
      )}
    </div>
  );
}
