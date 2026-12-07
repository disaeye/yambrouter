/**
 * Shared types for the console's downstream-client playground.
 *
 * The playground behaves like an API consumer: it speaks one of the gateway's
 * inbound protocols, authenticates with a gateway key, and reads the same SSE
 * and JSON shapes a real client would. These types model the conversation the
 * way a client holds it, not the way the gateway stores it.
 */

/** One inbound protocol the playground can consume. */
export type ProtocolId = "anthropic.messages" | "openai.chat" | "openai.responses";

/** A tool the client declares to the model. */
export interface ToolDefinition {
  name: string;
  description: string;
  parameters: Record<string, unknown>;
}

/** A tool invocation emitted by the model. */
export interface ToolCall {
  id: string;
  name: string;
  /** Raw JSON string, exactly as the model produced it. */
  args: string;
}

/** The client-side execution result of one tool call. */
export interface ToolResult {
  callId: string;
  name: string;
  content: string;
}

/** An image attached to a user turn, held as a data URL. */
export interface ImageAttachment {
  mime: string;
  dataUrl: string;
}

/** A turn in the client-side conversation. */
export type TurnMessage =
  | { role: "user"; text: string; image?: ImageAttachment }
  | {
      role: "assistant";
      text: string;
      reasoning?: string;
      toolCalls?: ToolCall[];
      result?: TurnResult;
    }
  | { role: "tool"; results: ToolResult[] };

/** Token accounting, normalized across protocols. */
export interface Usage {
  input: number;
  output: number;
  cached: number;
}

/** Everything needed to issue one downstream call. */
export interface TurnConfig {
  protocol: ProtocolId;
  key: string;
  model: string;
  system: string;
  messages: TurnMessage[];
  tools: ToolDefinition[];
  stream: boolean;
  temperature?: number;
  maxTokens: number;
  sessionId: string;
  strategy: string;
  /** When set, this body is sent verbatim instead of the generated one. */
  customBody?: string;
}

/** One parsed SSE frame. */
export interface StreamFrame {
  index: number;
  event: string;
  data: string;
  atMs: number;
}

/** One tool-call fragment. */
export interface ToolDelta {
  index: number;
  id?: string;
  name?: string;
  argsDelta?: string;
}

/** The normalized delta carried by one frame or one non-streaming body. */
export interface FrameUpdate {
  text?: string;
  reasoning?: string;
  tools?: ToolDelta[];
  usage?: Partial<Usage>;
  stopReason?: string;
  /** Set when the frame itself reports an error. */
  error?: string;
}

/** What a non-streaming response body means, normalized. */
export interface ParsedResponse {
  text: string;
  reasoning: string;
  toolCalls: ToolCall[];
  usage: Partial<Usage>;
  stopReason: string;
  error?: string;
}

/** The complete outcome of one downstream call. */
export interface TurnResult {
  protocol: ProtocolId;
  path: string;
  status: number;
  requestId: string;
  requestBody: string;
  /** Request headers with the credential masked, for display only. */
  headers: Record<string, string>;
  text: string;
  reasoning: string;
  toolCalls: ToolCall[];
  usage: Usage;
  stopReason: string;
  frames: StreamFrame[];
  framesTruncated: boolean;
  error: string | null;
  firstTokenMs: number | null;
  totalMs: number;
  aborted: boolean;
  streamed: boolean;
}
