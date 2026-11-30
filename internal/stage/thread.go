package stage

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The kinds of a question thread's line: what the owner said in an open question's thread, and what the conversation
// replied there.
const (
	saidWhat    = "said"
	repliedWhat = "replied"
)

// Say stores something the owner says in an open question's thread that is not an answer, and returns the thread line
// it logged. The words are required, and the place must be empty or one of the Place constants. The design must be a
// stored design and the question one of its questions, and a settled question is a failed precondition. The question
// stays unanswered, and the owner's line is owed to the design's working conversation.
func (s *Service) Say(
	ctx context.Context,
	req *connect.Request[v1.StageSayRequest],
) (*connect.Response[v1.StageSayResponse], error) {
	design, seq, words, place := req.Msg.GetDesign(), req.Msg.GetQuestion(), req.Msg.GetWords(), req.Msg.GetPlace()
	if err := requireField("words", words); err != nil {
		return nil, err
	}
	if err := checkPlace(place); err != nil {
		return nil, err
	}
	if _, err := s.readDesign(ctx, design); err != nil {
		return nil, err
	}
	if _, err := s.openQuestion(ctx, design, seq); err != nil {
		return nil, err
	}
	session, err := s.callerSession(ctx, callerOf(req.Header()))
	if err != nil {
		return nil, err
	}
	logged, err := s.appendThreadLine(ctx, design, place, loggedCall{
		Session: session, What: saidWhat, IDs: []string{questionID(seq)}, Words: words,
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.StageSayResponse{Line: logged}), nil
}

// Reply stores the working conversation's reply in an open question's thread, and returns the thread line it logged.
// The caller must resolve to a session, since only the conversation replies. The words are required. The design must be
// a stored design and the question one of its questions, and a settled question is a failed precondition. The reply
// does not settle the question.
func (s *Service) Reply(
	ctx context.Context,
	req *connect.Request[v1.StageReplyRequest],
) (*connect.Response[v1.StageReplyResponse], error) {
	design, seq, words := req.Msg.GetDesign(), req.Msg.GetQuestion(), req.Msg.GetWords()
	session, err := s.callerSession(ctx, callerOf(req.Header()))
	if err != nil {
		return nil, err
	}
	if session == "" {
		return nil, refuse(connect.CodePermissionDenied,
			"caller: resolves to no session, and design_reply is the conversation's")
	}
	if err = requireField("words", words); err != nil {
		return nil, err
	}
	if _, err = s.readDesign(ctx, design); err != nil {
		return nil, err
	}
	if _, err = s.openQuestion(ctx, design, seq); err != nil {
		return nil, err
	}
	logged, err := s.appendThreadLine(ctx, design, "", loggedCall{
		Session: session, What: repliedWhat, IDs: []string{questionID(seq)}, Words: words,
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.StageReplyResponse{Line: logged}), nil
}

// openQuestion returns the question numbered seq of design, which must be open. A question no design holds is not
// found, and a settled question is a failed precondition that says it is settled.
func (s *Service) openQuestion(ctx context.Context, design string, seq int64) (store.DesignQuestion, error) {
	question, err := s.cfg.Store.DesignQuestion(ctx, design, seq)
	if errors.Is(err, store.ErrNoQuestion) {
		return store.DesignQuestion{}, errors.Join(connect.NewError(connect.CodeNotFound, err))
	}
	if err != nil {
		return store.DesignQuestion{}, internalError(fmt.Errorf("read question %d of design %s: %w", seq, design, err))
	}
	if !question.Answered.IsZero() {
		return store.DesignQuestion{}, refuse(connect.CodeFailedPrecondition, fmt.Sprintf("%s is settled", questionID(seq)))
	}
	return question, nil
}

// checkSaidLine returns an invalid argument unless the design's log holds a said line numbered line whose ids name the
// question numbered seq. A failed read is an internal error.
func (s *Service) checkSaidLine(ctx context.Context, design string, seq, line int64) error {
	lines, err := s.cfg.Store.DesignLog(ctx, design)
	if err != nil {
		return internalError(fmt.Errorf("read log of design %s: %w", design, err))
	}
	for _, logged := range lines {
		if logged.Seq == line && logged.What == saidWhat && slices.Contains(logged.IDs, questionID(seq)) {
			return nil
		}
	}
	return refuse(connect.CodeInvalidArgument,
		fmt.Sprintf("line: %d is not a said line of %s", line, questionID(seq)))
}

// checkPlace returns an invalid argument unless place is empty or one of the places an owner gives words in.
func checkPlace(place string) error {
	switch place {
	case "", store.PlaceDesign, store.PlaceContract, store.PlacePhone:
		return nil
	}
	return refuse(connect.CodeInvalidArgument, fmt.Sprintf("place: %q is not design, contract or phone", place))
}

// appendThreadLine appends the line of call to the design log of design, with place as its place, and returns the line
// as the log holds it. The line returned is the newest one that matches the appended line in every field but its seq,
// so a line another write appended since is not returned in its place. A failed append or read is an internal error.
func (s *Service) appendThreadLine(
	ctx context.Context, design, place string, call loggedCall,
) (*v1.StageLogLine, error) {
	line := designLogLine(design, s.cfg.Now().Unix(), call)
	line.Place = place
	if err := s.cfg.Store.AppendDesignLog(ctx, line); err != nil {
		return nil, internalError(fmt.Errorf("log %s of design %s: %w", call.What, design, err))
	}
	lines, err := s.cfg.Store.DesignLog(ctx, design)
	if err != nil {
		return nil, internalError(fmt.Errorf("read log of design %s: %w", design, err))
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if sameThreadLine(lines[i], line) {
			message := stageLogLineOf(lines[i])
			message.Place = lines[i].Place
			return message, nil
		}
	}
	return nil, internalError(fmt.Errorf("find logged %s of design %s", call.What, design))
}

// sameThreadLine reports whether logged holds the same line as line in every field but its seq.
func sameThreadLine(logged, line store.DesignLogLine) bool {
	return logged.Design == line.Design && logged.At == line.At && logged.Maker == line.Maker &&
		logged.Session == line.Session && logged.What == line.What && logged.Words == line.Words &&
		logged.Place == line.Place && slices.Equal(logged.IDs, line.IDs)
}
