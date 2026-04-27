## Description

<!-- Provide a brief description of the changes in this PR -->

## Type of Change

- [ ] Bug fix (non-breaking change which fixes an issue)
- [ ] New feature (non-breaking change which adds functionality)
- [ ] Breaking change (fix or feature that would cause existing functionality to not work as expected)
- [ ] Documentation update
- [ ] Performance improvement
- [ ] Code refactoring
- [ ] Test coverage improvement

## Changes Made

<!-- List the specific changes made in this PR -->

- 
- 
- 

## Testing

<!-- Describe the tests you ran to verify your changes -->

- [ ] Tested locally
- [ ] Added/updated unit tests
- [ ] Added/updated integration tests
- [ ] Manual testing performed

**Test scenarios:**
- 
- 

## Checklist

### Code Quality

- [ ] Code follows Go best practices
- [ ] Self-review of code completed
- [ ] Comments added for complex logic
- [ ] No unnecessary debug logs
- [ ] No hardcoded values (use config/env vars)
- [ ] `go fmt` applied
- [ ] `go vet` passes
- [ ] No golangci-lint warnings

### Functionality

- [ ] Changes work as expected
- [ ] No breaking changes to existing API
- [ ] Error handling implemented properly
- [ ] Edge cases considered and handled
- [ ] Graceful degradation for failures

### Documentation

- [ ] README updated (if needed)
- [ ] API documentation updated (docs/API.md)
- [ ] Config documentation updated (docs/CONFIG.md)
- [ ] Godoc comments added for exported functions
- [ ] AGENTS.md updated (if applicable)

### Testing

- [ ] All existing tests pass (`go test ./...`)
- [ ] New tests added for new functionality
- [ ] Test coverage maintained or improved
- [ ] Race detector passes (`go test -race`)

### Security

- [ ] No sensitive data exposed
- [ ] Input validation implemented
- [ ] SQL injection prevention (if applicable)
- [ ] SSRF protection maintained
- [ ] Header injection prevention
- [ ] Rate limiting considered

### Performance

- [ ] No performance regressions
- [ ] Database queries optimized (if applicable)
- [ ] Memory leaks checked
- [ ] Goroutine leaks prevented
- [ ] Context cancellation handled

### Platform Support

- [ ] Tested on target platforms (YouTube, Instagram, etc.)
- [ ] Fallback mechanisms work
- [ ] Cookie handling correct
- [ ] User-Agent handling appropriate

## Screenshots/Logs (if applicable)

<!-- Add screenshots or relevant log output -->

```
# Paste relevant logs here
```

## Related Issues

<!-- Link related issues using #issue_number -->

Closes #
Related to #

## Additional Notes

<!-- Any additional information that reviewers should know -->

## Deployment Notes

<!-- Any special deployment considerations -->

- [ ] Database migrations required
- [ ] Environment variables added/changed
- [ ] Dependencies added/updated (`go.mod`)
- [ ] Configuration changes needed
- [ ] Binary dependencies updated (ffmpeg, yt-dlp)

## Breaking Changes

<!-- If this is a breaking change, describe the impact and migration path -->

---

**Reviewer Checklist:**

- [ ] Code review completed
- [ ] Tests reviewed and passing
- [ ] Documentation adequate
- [ ] No security concerns
- [ ] Performance acceptable
- [ ] API compatibility maintained
