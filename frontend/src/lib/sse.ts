export interface ParsedSseEvent {
  id?: string;
  event: string;
  data: string;
  retry?: number;
}

export const parseSseBlock = (block: string): ParsedSseEvent | null => {
  const lines = block.replace(/\r\n?/g, '\n').split('\n');
  const data: string[] = [];
  let event = 'message';
  let id: string | undefined;
  let retry: number | undefined;

  for (const line of lines) {
    if (!line || line.startsWith(':')) continue;
    const separator = line.indexOf(':');
    const field = separator === -1 ? line : line.slice(0, separator);
    let value = separator === -1 ? '' : line.slice(separator + 1);
    if (value.startsWith(' ')) value = value.slice(1);

    if (field === 'data') data.push(value);
    if (field === 'event' && value) event = value;
    if (field === 'id') id = value;
    if (field === 'retry' && /^\d+$/.test(value)) retry = Number(value);
  }

  if (data.length === 0) return null;
  return { id, event, data: data.join('\n'), retry };
};

export class SseParser {
  private buffer = '';

  push(chunk: string): ParsedSseEvent[] {
    this.buffer += chunk.replace(/\r\n/g, '\n').replace(/\r/g, '\n');
    const events: ParsedSseEvent[] = [];
    let boundary = this.buffer.indexOf('\n\n');
    while (boundary !== -1) {
      const block = this.buffer.slice(0, boundary);
      this.buffer = this.buffer.slice(boundary + 2);
      const event = parseSseBlock(block);
      if (event) events.push(event);
      boundary = this.buffer.indexOf('\n\n');
    }
    return events;
  }

  flush(): ParsedSseEvent[] {
    const remainder = this.buffer.trim();
    this.buffer = '';
    if (!remainder) return [];
    const event = parseSseBlock(remainder);
    return event ? [event] : [];
  }
}

export async function consumeSse(
  stream: ReadableStream<Uint8Array>,
  onEvent: (event: ParsedSseEvent) => void | Promise<void>,
  signal?: AbortSignal
) {
  const reader = stream.getReader();
  const decoder = new TextDecoder();
  const parser = new SseParser();
  const abort = () => {
    void reader.cancel().catch(() => undefined);
  };
  signal?.addEventListener('abort', abort, { once: true });

  try {
    while (true) {
      if (signal?.aborted) break;
      const { done, value } = await reader.read();
      if (done) break;
      const events = parser.push(decoder.decode(value, { stream: true }));
      for (const event of events) {
        if (signal?.aborted) break;
        await onEvent(event);
      }
    }
    const tail = decoder.decode();
    for (const event of [...parser.push(tail), ...parser.flush()]) {
      if (signal?.aborted) break;
      await onEvent(event);
    }
  } finally {
    signal?.removeEventListener('abort', abort);
    reader.releaseLock();
  }
}

