@issue-10
Feature: Release version
  So that a user can tell which release is running
  The server reports the version that the release build injects

  Scenario: A development build reports "dev"
    When I connect to the server
    Then the server reports version "dev"
