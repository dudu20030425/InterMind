import { describe, expect, it } from 'vitest';
import { SseParser } from '../sse';

describe('SseParser', () => {
  it('assembles events split across network chunks', () => {
    const parser = new SseParser();
    expect(parser.push('event: session_id\ndata: {"session_')).toEqual([]);
    expect(parser.push('id":"s1","type":"session_id"}\n\nevent: start\n')).toEqual([
      {
        event: 'session_id',
        id: undefined,
        retry: undefined,
        data: '{"session_id":"s1","type":"session_id"}',
      },
    ]);
    expect(parser.push('data: {"type":"start"}\n\n')).toEqual([
      {
        event: 'start',
        id: undefined,
        retry: undefined,
        data: '{"type":"start"}',
      },
    ]);
  });

  it('supports CRLF, comments, ids and multiline data', () => {
    const parser = new SseParser();
    const events = parser.push(
      ': keepalive\r\nid: 42\r\nevent: question\r\ndata: line one\r\ndata: line two\r\n\r\n'
    );
    expect(events).toEqual([
      {
        id: '42',
        event: 'question',
        data: 'line one\nline two',
        retry: undefined,
      },
    ]);
  });

  it('flushes a trailing frame at end of stream', () => {
    const parser = new SseParser();
    expect(parser.push('event: complete\ndata: {"type":"complete"}')).toEqual([]);
    expect(parser.flush()).toEqual([
      {
        id: undefined,
        event: 'complete',
        retry: undefined,
        data: '{"type":"complete"}',
      },
    ]);
  });
});

